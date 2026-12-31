# 0002. Platforms, distribution and testing

**Status:** accepted
**Date:** 31 December 2026
**Issue:** none yet; it is opened with the pull request of this proposal

The amendments are made in the specification, the cases, the plans and the other documents.

The remaining decisions, among them R-12, a further question on the facts that are not established, and open decision D-164 were answered on 31 December 2026. Their amendments are made. The letters are those of the options in "Remaining decisions for the maintainer" and of the former entry D-164. R-3, R-7 and R-11 were answered last; they had been open decisions D-283, D-287 and D-291.

| Decision | Answer |
|---|---|
| R-1 | b: the job with a Debian 13 virtual machine runs before every release and reports. It never blocks a release |
| R-2 | a for Release 1: no Developer ID signature and no notarisation. Then c: decided later, from what users report |
| R-3 | a: no library for containers is added. The tests keep the helper `internal/testserver`; a concrete need that it cannot meet is decided with a decision record, as every dependency is |
| R-4 | c: `xcode-27` is the gate, and `macos-26` also runs and reports without blocking |
| R-5 | a: a formula, written by the release workflow from a template, in the tap repository `brmnl/homebrew-tap` |
| R-6 | a: the same folders as on Linux |
| R-7 | a: the requirements of distribution keep their tier lines. DST-001 to DST-004 and DST-008 to DST-011 stay `Core` and stay in milestone M12; DST-005, DST-006, DST-012, DST-013, DST-041 and DST-042 are `Release 1` |
| R-8 | c: in every release a restart of the Docker service in the host suite and a stop and start of a test server in the container suite, and a reboot of the virtual machine of the Debian job whenever that job runs |
| R-9 | a: the complete matrix also runs once a week, without publishing |
| R-10 | a: the current release of Fedora and one distribution that is compatible with Enterprise Linux 10, each tested in its official container image on the hosted runners. The documents name AlmaLinux 10 (open decision D-294). Arch Linux on arm64 moves to Tier 2 |
| R-11 | a: the start time of DST-001 is the median of 20 consecutive starts of `starshift version` on the hosted runner of the platform, after one start that is not counted. The limit is one of elapsed time, because a start is felt as elapsed time, and the median over 20 starts keeps single slow starts on a shared runner from failing a release |
| R-12 | a: a workflow that is started by hand prints the properties of the hosted runners |
| D-164 | a: HST-037 names both implementations of the core utilities, and every fixed script is tested on Ubuntu 26.04 |

The workflow of R-12 ran once, on 31 December 2026: https://github.com/brmnl/starshift/actions/runs/52971928189. What it printed is in the facts F-480 and F-805 to F-819 of [docs/design/assumptions.md](../design/assumptions.md), and [plan 0002](../plans/0002-implementation-and-tests.md), "What the hosted runners hold", states what follows for the suites. The body of this proposal is unchanged and gives the state before that run. For the list "Facts not established" the run means:

| Point | State after the run |
|---|---|
| 1 | Settled: the arm64 runners hold no `/dev/kvm`. The amd64 runners hold it, for root and the group `kvm` (F-808) |
| 2 | Settled: the four Ubuntu images hold an SSH server that listens on port 22. Its configuration was not read (F-810) |
| 3 | Settled: AppArmor is active on the four Ubuntu images, and they hold nftables, iptables and ufw. Whether ufw is active was not read (F-807, F-812) |
| 4 | Settled for `macos-26`, where a server listens on port 22. Not established for `xcode-27`. No login was tried (F-819) |
| 5 | Settled: OpenSSH 10.5p1 on macOS 26.7.3 and 10.3p1 on macOS 27.0.1 (F-816) |
| 8 | Settled: `TMPDIR` has 49 bytes on both labels, and `/bin/sh` is a file of its own that reports Bash 3.2.57 (F-816, F-817) |
| 9 | In part: `sha256sum` exists in `/sbin`, and the `shasum` that a step finds first is that of Homebrew, which knows `--ignore-missing`. The options of `sha256sum` and the `shasum` of macOS itself were not read (F-818) |
| 10 | Not settled: `go` is not on the `PATH` of a step, and the tool cache holds Go 1.27.5. No Go program was run (F-815) |
| 11 | Settled: on the Ubuntu 26.04 images `sync` and `date` are the programs of uutils 0.10.0, and `mv` is that of GNU coreutils 9.7 (F-811) |
| 13 | In part: the kernels hold the modules `sch_netem`, `nfsd` and `nfs`, which were not loaded, and the images hold no programs of a network file system server. Whether the modules load was not tried (F-813) |
| 6, 7, 12, 14 | Not touched by the run |

## Summary

`starshift` gains macOS on arm64 as a platform of the operator machine, beside Linux on amd64 and arm64. Native Windows stays deferred, without a date, and users of Windows are pointed to WSL2. Servers stay Linux on amd64 and arm64, and `server setup` keeps installing Docker Engine on Debian stable and Ubuntu LTS only.

A release consists of archives for the three platforms, `.deb` and `.rpm` packages, a package in the Arch User Repository and a Homebrew formula, with checksums, a signature, build provenance and a bill of materials. All of it is part of Release 1.

Every test runs automatically on the free standard hosted runners of GitHub. Two kinds of tests against real components complement each other: servers in containers on a Linux runner, and the runner itself as a real Ubuntu host. The documents and the release notes name three states for every platform: verified on a host, verified in a container userspace, not verified. What cannot be tested on hosted runners is listed and deferred. No manual test becomes a duty before a release.

The goal is testing and release quality that meets or exceeds that of established deployment tools.

This proposal changes nothing by itself. It states the amendments to the specification, the cases, the plans and the workflows that would follow, for approval.

## Problem

1. **The operator machine is Linux only.** DST-020 publishes no binary for macOS, and [docs/spec/18-deferred-and-excluded.md](../spec/18-deferred-and-excluded.md) names macOS as the first work after Release 1. A large part of the people who would run `starshift` from a workstation use a Mac.
2. **The commitment of Tier 1 cannot be kept as written.** DST-019 promises that "the complete acceptance suite runs on every combination before every release" on installations of Debian 13, Ubuntu 24.04 LTS and Ubuntu 26.04 LTS, on amd64 and arm64. No machine is rented ([plan 0002](../plans/0002-implementation-and-tests.md), "Decisions"). GitHub offers no hosted runner with Debian. How the suite runs is open decision D-008.
3. **The integration tests run on no runner.** They start a privileged container on the runner, which is a change of a workflow and waits for an answer (open decision D-037).
4. **The distribution is narrower than its users.** DST-010 offers the archive, a package for Arch Linux and `.deb` packages. It has no package for RPM-based distributions and none for macOS, and it lists an optional container image of the tool that nothing in the plans builds.
5. **Several requirements name what a hosted runner cannot provide**, for example a reboot of a server or a load generator on a separate machine, without saying how a release is verified where that is missing.

## Proposed behaviour

### What changes for a user

**Platforms of the operator machine.**

| Platform | Support | Verification before every release |
|---|---|---|
| Linux on amd64 and arm64 | As today | Natively on the Ubuntu runners; Debian 13 and Arch Linux in a container userspace |
| macOS on arm64 (Apple Silicon), the newest major version only | New | Natively on the macOS runner: the command line, the static commands, the handling of the OpenSSH client, file modes and folders. Deployment, build and delivery through the local registry are verified on Linux only, and the documents say so |
| Windows, native, on amd64 and arm64 | Deferred without a date | None. The documentation points to WSL2 with the Linux binary |
| Macs with Intel processors | Out of scope | None. No binary is published |

- **macOS.** A user of a Mac with Apple Silicon installs `starshift` with Homebrew from the tap of the project, or downloads the archive on the command line and verifies it. The commands, the configuration and the output are those of Linux.
- **macOS without notarisation.** The binary carries no Developer ID signature and is not notarised. A binary that was downloaded through a browser is stopped by Gatekeeper at its first start. The documentation says so plainly and names the two supported ways. It never tells a user to switch off, weaken or bypass a security mechanism.
- **Windows.** The architecture of SSH, shell execution, file modes and process handling stays as it is; nothing is changed to accommodate Windows. WSL2 is no build target and has no tests of its own. Its known limits are documented. Example: a project on the Windows drive has open file modes there, so the check of SCT-003 refuses a secret file (`secret.file_permissions`); the project belongs in the Linux file system.
- **Packages.** `.rpm` packages are published beside the `.deb` packages, both as assets of the release. A package for a platform of the operator machine says nothing about servers.
- **States of verification.** The compatibility matrix and the release notes of every release name, for every Tier 1 platform, one of three states: verified on a host, verified in a container userspace, not verified.

### What does not change

- **Servers.** Linux on amd64 and arm64. Nothing of the tool is installed on a server.
- **`server setup`.** It installs Docker Engine on Debian stable and Ubuntu LTS, which are Tier 1 as today. Installation on RPM-based distributions stays deferred. No security requirement is weakened to widen the list of distributions. Support with SELinux is a separate, later question.
- **Other distributions.** A server that meets the prerequisites is not refused because of its distribution (DST-019, unchanged in this point).
- **Security of a release.** Keyless signing, the checksum file, build provenance, the bill of materials, the reproducible-build check and the rule that no artefact is built or uploaded by hand (DST-004 to DST-009) stay as they are.
- **Commands, configuration, output, exit classes and guarantees.** None changes.

### Distribution

| Way | Platforms | Content |
|---|---|---|
| Archive with the binary, as an asset of the release | Linux amd64, Linux arm64, macOS arm64 | The binary, the licence text, the notices file |
| `.deb` packages, as assets of the release | Linux amd64, arm64 | As DST-013 states today |
| `.rpm` packages, as assets of the release | Linux amd64, arm64 | The same content as the `.deb` packages |
| Package in the Arch User Repository | Linux amd64, arm64 | As DST-012 states today |
| Homebrew formula in a tap of the project | macOS arm64 | The binary of the archive, unchanged |

Every archive and package is covered by `checksums.txt`, its signature, build provenance and a bill of materials.

Deferred: native Windows on amd64 and arm64; container images of the tool itself for several architectures; signed APT and RPM repositories of the project; installation of Docker Engine on RPM-based servers; WinGet and further package managers.

**Release tooling.** Candidates, all free and established:

| Task | Candidate | Fact |
|---|---|---|
| Build of the three binaries, archives, checksums, the definition for the Arch User Repository | GoReleaser, open-source edition | F-461, F-462 |
| `.deb` and `.rpm` packages | nFPM, which GoReleaser contains | Facts checked, 14 |
| Signature of `checksums.txt` | cosign, keyless | F-463, F-464 |
| Bill of materials in SPDX JSON | Syft, which GoReleaser calls by default | Facts checked, 14 |
| Build provenance | The attestation action of GitHub | F-468 |
| Verification by a user | cosign, the GitHub CLI | F-464, F-470 to F-473 |

Each tool and its version is checked at its source and pinned when the workflow is written. Adding the release workflow is a change of its own, asked for first ([AGENTS.md](../../AGENTS.md), "Boundaries"). The macOS binary is cross-compiled on a Linux runner (F-428); the Go linker signs it ad hoc (Facts checked, 9). The macOS runner tests the binary and builds nothing that is published.

**Homebrew without notarisation.** Homebrew puts the quarantine attribute on what a cask downloads, so that Gatekeeper checks it, and removes casks that fail that check from its own repository (Facts checked, 11). The cask generator of GoReleaser therefore offers a hook that removes the attribute, and its documentation says that this bypasses a protection of macOS. This proposal does not use that hook. It proposes a formula, which installs the binary of the archive with its checksum, as DST-012 does for Arch Linux. GoReleaser has deprecated its formula generator, so the release workflow writes the few lines of the formula from a template of the repository. That a formula download is not quarantined is derived and not stated by Homebrew; the macOS job verifies it (Facts not established, 7). The form is remaining decision R-5.

## Specification changes

Each amendment gives the present wording and the proposed wording. A sentence or a row that is not quoted stays as it is. Two requirements are new and take the next free numbers, DST-041 and DST-042. One requirement is withdrawn, DST-014; its number is not reused.

### 17. Distribution and compatibility

**Introduction of section 1.**

| | Wording |
|---|---|
| Present | `<os>` for `linux`, `<arch>` for `amd64` or `arm64` |
| Proposed | `<os>` for `linux` or `darwin`, `<arch>` for `amd64` or `arm64` |

**DST-001 Self-contained binaries.**

| | Wording |
|---|---|
| Present | The binaries shall be statically linked. The release pipeline shall fail when an uncompressed binary exceeds 32 MiB, when `starshift version` takes longer than 50 ms, or when a binary is linked against any other library. |
| Proposed | The Linux binaries shall be statically linked; the macOS binary, which cannot be, shall be built without cgo and linked only against the system libraries that the Go toolchain links into such a build. The release pipeline shall fail when an uncompressed binary exceeds 32 MiB, when the median of 20 consecutive starts of `starshift version` on the hosted runner of the platform, after one start that is not counted, exceeds 50 ms, or when a binary is linked against a library that this requirement does not allow. |

| | Row of the table |
|---|---|
| Present | `Linux` / `amd64, arm64` / `Kernel 3.2` |
| Proposed, first row | Unchanged |
| Proposed, new row | `macOS` / `arm64` / The newest major version at the time of the release (DST-020) |

The measured binary of today imports `/usr/lib/libSystem.B.dylib` and `/usr/lib/libresolv.9.dylib` (Facts checked, 9). The way the start time is measured is remaining decision R-11.

**DST-002 Artefacts of a release.**

| | Wording |
|---|---|
| Present | Every release shall consist of the artefacts of the table for the tier reached, published as assets of the release `v<version>` of the repository `brmnl/starshift`. |
| Proposed | Every release shall consist of the artefacts of the table, published as assets of the release `v<version>` of the repository `brmnl/starshift`. |

The column `Tier` of the table is removed: no version is published before the Release 1 tier is complete ([plan 0002](../plans/0002-implementation-and-tests.md), "Decisions"), so every release holds every row. The tier lines of the requirements are remaining decision R-7.

| | Row of the table |
|---|---|
| Present | `starshift_<version>_linux_amd64.tar.gz`, `starshift_<version>_linux_arm64.tar.gz` / The Linux binary, the licence text and the notices file |
| Proposed | `starshift_<version>_linux_amd64.tar.gz`, `starshift_<version>_linux_arm64.tar.gz`, `starshift_<version>_darwin_arm64.tar.gz` / The binary of the platform, the licence text and the notices file |
| Proposed, new row after the `.deb` packages | `starshift-<version>-1.x86_64.rpm`, `starshift-<version>-1.aarch64.rpm` / RPM packages (DST-042) |

**DST-008 Verification of a download.**

| | Wording |
|---|---|
| Present | The documentation shall present the steps of the table, in this order, as the standard way to install from a release archive. From the tier at which build provenance exists (DST-006), it may offer the alternative to steps 2 and 3, always with `--signer-workflow` and `--source-ref`, whose values each release publishes (DST-040). It shall present no way to install that downloads a script and passes it to a shell. |
| Proposed | The documentation shall present the steps of the table, in this order, as the standard way to install from a release archive on every platform of DST-001, with the download made by a command-line program. It may offer the alternative to steps 2 and 3, always with `--signer-workflow` and `--source-ref`, whose values each release publishes (DST-040). It shall present no way to install that downloads a script and passes it to a shell, and no step that switches off, weakens or bypasses a security mechanism of the operating system. For macOS it shall state that the binary carries no Developer ID signature and is not notarised, that Gatekeeper therefore stops the first start of a binary that was downloaded through a browser, and that the supported ways are the steps of this table and Homebrew (DST-041). |

| | Row of the table |
|---|---|
| Present, step 1 | Download the archive for the platform, `checksums.txt` and `checksums.txt.sigstore.json` from the release `v<version>` |
| Proposed, step 1 | Download the archive for the platform, `checksums.txt` and `checksums.txt.sigstore.json` from the release `v<version>` with a command-line program such as `curl` |
| Present, step 3 | `sha256sum --check --ignore-missing checksums.txt` |
| Proposed, step 3 | On Linux: `sha256sum --check --ignore-missing checksums.txt`. On macOS: `shasum -a 256 --check --ignore-missing checksums.txt` |

The command for macOS is confirmed on the runner before the amendment is made (Facts not established, 9).

**DST-010 Installation methods.**

| | Wording |
|---|---|
| Present | Every method shall install the binary of the release unchanged. |
| Proposed | Every method shall install the binary of the release unchanged. A method states the platforms of the operator machine on which it installs `starshift`; it states nothing about the platforms of servers (DST-019). |

| Priority | Present row | Proposed row |
|---|---|---|
| 1 | Verified download of the release archive / All platforms of DST-001 / Core / DST-008, DST-011 | Unchanged |
| 2 | Package for Arch Linux in the Arch User Repository / Linux amd64, arm64 / Release 1 / DST-012 | Homebrew formula in the tap of the project / macOS arm64 / Release 1 / DST-041 |
| 3 | Debian and Ubuntu packages as release assets / Linux amd64, arm64 / Release 1 / DST-013 | Package for Arch Linux in the Arch User Repository / Linux amd64, arm64 / Release 1 / DST-012 |
| 4 | Container image for use in CI (optional) / Linux amd64, arm64 / Release 1 / DST-014 | Debian and Ubuntu packages as release assets / Linux amd64, arm64 / Release 1 / DST-013 |
| 5 | None | RPM packages as release assets / Linux amd64, arm64 / Release 1 / DST-042 |

**DST-011 Installation from the release archive.**

| | Wording |
|---|---|
| Present | The binary works from any folder, has no installation step of its own and needs no elevated privileges when the target folder belongs to the user. |
| Proposed | The binary works from any folder, has no installation step of its own and needs no elevated privileges when the target folder belongs to the user. On macOS this holds for an archive that was downloaded with a command-line program (DST-008). |

**DST-014 Container image for CI.** Withdrawn. A container image of the tool is deferred ([18-deferred-and-excluded.md](../spec/18-deferred-and-excluded.md), new row below). The requirement is optional today ("may publish"), so no user loses a promised artefact. [Decision 0018](../decisions/0018-keyless-signing-of-release-artefacts.md) names the image in one sentence, which would be removed.

**DST-016 Files on the operator machine.**

| | Wording |
|---|---|
| Present | Removing the binary and these folders removes `starshift` from the operator machine completely and has no effect on any server. |
| Proposed | The folders and their defaults are the same on Linux and on macOS. Removing the binary and these folders removes `starshift` from the operator machine completely and has no effect on any server. |

| | Row of the table |
|---|---|
| Present | Run time: sockets and temporary files of a running command / `$XDG_RUNTIME_DIR/starshift/` / A private folder in the temporary directory of the system |
| Proposed | Run time: sockets and temporary files of a running command / `$XDG_RUNTIME_DIR/starshift/` / A private folder in the directory that `TMPDIR` names, otherwise in `/tmp`. macOS sets no `XDG_RUNTIME_DIR`, so this default applies there |

This is what the code does today (`internal/transport/runtime.go`, `internal/output/logfile.go`). The choice between these folders and the folders under `~/Library` on macOS is remaining decision R-6. With the recommended answer, CLI-034 needs no change.

**DST-017 Prerequisites per operation.**

| | Wording |
|---|---|
| Present | Programs that hooks and secret commands call, such as a scanner or the command line of a password manager, are prerequisites of the project, not of `starshift`. |
| Proposed | Programs that hooks and secret commands call, such as a scanner or the command line of a password manager, are prerequisites of the project, not of `starshift`. On macOS the Docker Engine of the rows on builds runs in a virtual machine that a product of the user provides: `starshift` installs, starts and configures no such product, and delivery through the local registry needs a container port published on `127.0.0.1` to be reachable from the operator machine and from that engine. |

**DST-019 Server platforms.**

| | Wording |
|---|---|
| Present | Servers shall be supported in the two tiers of the table. A server belongs to Tier 2 because of what `server check` observes: `starshift` shall not refuse a server because of the name or version of its distribution. Changes to the tiers are announced in the release notes. |
| Proposed | Servers shall be supported in the two tiers of the first table. A server belongs to Tier 2 because of what `server check` observes: `starshift` shall not refuse a server because of the name or version of its distribution. Before every release the suites of the second table shall run, and the compatibility matrix (DST-022) and the release notes (DST-040) shall give every Tier 1 combination of distribution and architecture the state of verification that the suites of that release established, and no other. Changes to the tiers are announced in the release notes. |

| | Commitment of the row `Tier 1` |
|---|---|
| Present | The complete acceptance suite runs on every combination before every release, with dual-stack servers and with servers reachable over IPv6 only. `server setup` installs Docker Engine ([02-servers-and-ssh.md](../spec/02-servers-and-ssh.md), HST-045). A defect blocks a release |
| Proposed | The container suite and the host suite of the second table run before every release, and a release is not published while one of them fails. `server setup` installs Docker Engine ([02-servers-and-ssh.md](../spec/02-servers-and-ssh.md), HST-045). A defect on a Tier 1 platform blocks a release, whatever the state of verification of that platform |

The platforms of the row `Tier 1` and the rows `Tier 2` and `Not supported` stay as they are.

New second table of the requirement:

| Suite | What it verifies | Against | Runs for | State it establishes |
|---|---|---|---|---|
| Container suite | Deployments, rollback, the traffic switch under load with counted failures, recovery after an interruption, locks, secrets, hooks, and several projects on one server | Several independent servers, each a container with the packages, the shell and the utilities of the distribution, an SSH server and a Docker Engine of its own; dual-stack servers and servers reachable over IPv6 only; a registry and a certificate authority inside the test environment | Every Tier 1 distribution on amd64 and on arm64, with Docker Engine and the ingress image at the minimum and at the newest supported version (DST-021) | Verified in a container userspace |
| Host suite | `server setup` installing Docker Engine, the Docker service under the init system, the restart of the daemon and what survives it, AppArmor where it is active, a firewall on the host, the modes and owners of the state directory, `server check`, and a deployment | An installation of the distribution with its own init system and kernel, reached over SSH | Ubuntu 24.04 LTS and Ubuntu 26.04 LTS on amd64 and on arm64 | Verified on a host |
| Neither | | | Whatever neither suite ran for | Not verified |

What this keeps and what it changes:

- The security commitment is not lowered. The tests of SEC-027 run in both suites, and a defect on any Tier 1 platform blocks a release.
- Debian 13 is verified in a container userspace on both architectures. Its host level depends on remaining decision R-1 for amd64 and is not verified on arm64.
- What depends on the init system, the kernel or the AppArmor profiles of a distribution is verified only where the host suite runs. The test server loads no AppArmor profile into the kernel of the runner (`internal/testserver/image/Dockerfile`).

**DST-020 Platforms of the operator machine.**

| | Wording |
|---|---|
| Present | The operator machine shall be supported on Linux at the levels of the table. Any CI system that can run the Linux binary is supported; `starshift` needs no integration that is specific to one CI system. macOS and Windows are deferred as platforms of the operator machine ([18-deferred-and-excluded.md](../spec/18-deferred-and-excluded.md)): no binary for macOS or Windows shall be published. |
| Proposed | The operator machine shall be supported on Linux and on macOS at the levels of the table, whose states of verification are those of DST-019. Any CI system that can run a binary of DST-001 is supported; `starshift` needs no integration that is specific to one CI system. On macOS only the newest major version is supported, on arm64 only. Native Windows is deferred ([18-deferred-and-excluded.md](../spec/18-deferred-and-excluded.md)): no binary for Windows shall be published, and the documentation shall name the Linux binary in WSL2 as the way to use `starshift` on Windows, state that WSL2 is no build target and has no tests of its own, and state its known limits. |

| Level | Present row | Proposed row |
|---|---|---|
| Tier 1 | Linux on amd64 and arm64: Arch Linux and distributions derived from it, Debian 13, Ubuntu 24.04 LTS and 26.04 LTS. The test suite for the operator machine runs on each before every release. A defect blocks a release | Split into the three rows below |
| Tier 1, verified on a host | None | Ubuntu 24.04 LTS and 26.04 LTS on amd64 and arm64. The test suite for the operator machine runs natively on each before every release, with deployments to servers in containers. A defect blocks a release |
| Tier 1, verified on a host without deployment | None | macOS on arm64, the newest major version. The unit tests and the tests of the command line, of the static commands, of the handling of the OpenSSH client, of file modes and of folders run natively before every release, and connect to nothing outside their runner. Deployment, build and delivery through the local registry are verified on Linux only. A defect blocks a release |
| Tier 1, verified in a container userspace | None | Debian 13 on amd64 and arm64, and Arch Linux on amd64. The test suite for the operator machine runs in a container with the userspace of the distribution before every release, with the installation, the upgrade and the removal of the package of that distribution. A defect blocks a release |
| Tier 2 | Any other Linux distribution with kernel 3.2 or later and the OpenSSH client 8.9 or later. Expected to work, not tested for releases | Any other Linux distribution with kernel 3.2 or later and the OpenSSH client 8.9 or later, Arch Linux on arm64, distributions derived from Arch Linux and a Linux distribution in WSL2 among them. Expected to work, not tested for releases |

Arch Linux on arm64 moves to Tier 2, because its official container image exists for amd64 only (Facts checked, 13). This and the RPM-based distributions of the package tests are remaining decision R-10.

**DST-021 Supported versions of components.**

| | Wording |
|---|---|
| Present | The conformance tests of every release shall run against the minimum and against the newest supported version of each component. |
| Proposed | The container suite of every release (DST-019) shall run against the minimum and against the newest supported version of each component of a server, and the test suite for the operator machine against the minimum version of the OpenSSH client and of Buildx in a container and against the versions that the platforms of DST-020 ship. |

| | Row of the table |
|---|---|
| Present | Bash; `sync` of GNU coreutils; `flock` of util-linux / Server / Bash 4.0 or later; coreutils 8.24 or later; `flock` present / HST-037 |
| Proposed | Bash; `sync` of the core utilities; `flock` of util-linux / Server / Bash 4.0 or later; GNU coreutils 8.24 or later, or the implementation of the core utilities that a Tier 1 distribution ships in its place; `flock` present / HST-037 |

**DST-022 Compatibility matrix.**

| Row | Present content | Proposed content |
|---|---|---|
| Bash and core utilities on servers | Minimum versions of Bash and of the package that provides `sync` | Minimum versions of Bash and of GNU coreutils, and the implementations of the core utilities that were tested |
| Server platforms | Tier 1 distributions and architectures | Tier 1 distributions and architectures, each with its state of verification for this release (DST-019) and the runner image and kernel on which it was established |
| Platforms of the operator machine | Tier 1 and Tier 2 platforms | Tier 1 and Tier 2 platforms, each Tier 1 platform with its state of verification (DST-020); for macOS the version tested and the statement that deployments are verified on Linux only; for Windows the reference to WSL2 |

**DST-035 Quick start.**

| | Wording |
|---|---|
| Present | An automated test shall run every command of the quick start against a fresh Tier 1 server before every release and require exactly these classes. |
| Proposed | An automated test shall run every command of the quick start against a fresh Tier 1 server that is verified on a host (DST-019), with a certificate from a certificate authority inside the test environment, before every release and require exactly these classes. |

**DST-040 Release notes and upgrade notes.** One item is added to the table:

| | Item of the release notes |
|---|---|
| Proposed, new | The state of verification of every Tier 1 platform of servers and of the operator machine for this release (DST-019, DST-020), and what was not verified |

**DST-041 Homebrew formula.** New.

> **Tier:** Release 1
> The project shall maintain a Homebrew tap, and the release pipeline shall update its formula `starshift` for every release. The formula shall install the binary of the release archive for macOS arm64 unchanged and shall contain no step that removes or changes an extended attribute, a signature or a security setting. The documentation shall give the command that installs the formula by its full name, so that a user trusts this one formula and not the whole tap.

| Property | Value |
|---|---|
| Installs | The binary of the release archive for macOS arm64, the licence text, completion scripts for Bash, Zsh and Fish |
| Integrity | The formula contains the SHA-256 checksum of the archive; the installation fails when the downloaded archive does not match |
| Dependencies | None: macOS ships the OpenSSH client. Optional: Git, Docker with Buildx |

**DST-042 RPM packages.** New.

> **Tier:** Release 1
> Every release shall contain packages in the `.rpm` format for x86_64 and aarch64. A package shall contain no script that runs at installation or removal, start no service and add no package source. It is listed in `checksums.txt` and verified like an archive (DST-008) before it is installed with the package manager; an upgrade is the installation of the package of a newer release. A package repository is not part of Release 1 ([18-deferred-and-excluded.md](../spec/18-deferred-and-excluded.md)), and the package states nothing about RPM-based distributions as servers (DST-019).

| Property | Value |
|---|---|
| Installs | `/usr/bin/starshift`, completion scripts for Bash, Zsh and Fish, the licence text under `/usr/share/licenses/starshift/` |
| Dependencies | The OpenSSH client; recommended: Git |

The package carries no signature of its own, because the project holds no long-lived signing key (DST-004). Whether the package managers of the RPM family install such a local package without an override was not checked (Facts not established, 12). A family whose package manager needs an override is not documented as an installation method (DST-008).

### 02. Servers and SSH

**HST-009 The OpenSSH client.**

| | Wording |
|---|---|
| Present | The client versions that are tested are stated in [17-distribution-and-compatibility.md](../spec/17-distribution-and-compatibility.md) (DST-021). |
| Proposed | The client versions that are tested on each platform of the operator machine are stated in [17-distribution-and-compatibility.md](../spec/17-distribution-and-compatibility.md) (DST-021, DST-022); on macOS the client that the operating system ships is sufficient, and no other client needs to be installed. |

**HST-011 Generated configuration and runtime directory.**

| | Wording |
|---|---|
| Present | The runtime directory (mode 0700, file mode 0600) lies under `$XDG_RUNTIME_DIR` when that names a usable directory, otherwise under the temporary directory of the system; it is removed when the invocation ends, also after a failure or a signal, and never holds private key material. |
| Proposed | The runtime directory (mode 0700, file mode 0600) lies under `$XDG_RUNTIME_DIR` when that names a usable directory, otherwise under the directory that `TMPDIR` names when it is an absolute path, otherwise under `/tmp`; it is removed when the invocation ends, also after a failure or a signal, and never holds private key material. |

**HST-017 One shared connection per server.**

| | Wording |
|---|---|
| Present | The control socket lies in the runtime directory under a path of at most 100 bytes that is not derived from the address of the server; `starshift` never uses, creates or removes a control socket elsewhere, including one that the SSH configuration of the operator names. |
| Proposed | The control socket lies in the runtime directory under a name of at most 16 bytes that is not derived from the address of the server, and the client addresses it by that name from the runtime directory, so that the limit of the operating system on the length of a socket path is met wherever the runtime directory lies; `starshift` never uses, creates or removes a control socket elsewhere, including one that the SSH configuration of the operator names. |

Reason: with the usual form of `TMPDIR` on macOS, the absolute path of the socket has 102 bytes (49 for the directory, 36 for the folder of the invocation, 17 for the separator and the name). The code already starts the client in the runtime directory and gives the socket by its name (`internal/transport/connection.go`), so the behaviour does not change. The form of `TMPDIR` is in Facts not established, 8, and the limit itself is the unverified fact F-053.

**HST-037 What a server provides.**

| | Wording |
|---|---|
| Present | a `sync` that accepts a file or a directory as its operand (GNU coreutils 8.24 or later) |
| Proposed | a `sync` that accepts a file or a directory as its operand (GNU coreutils 8.24 or later, or the implementation of the core utilities that a Tier 1 distribution ships in its place, as Ubuntu 26.04 LTS does) |

This is option a of open decision D-164. `server check` already tests the behaviour of `sync` and not the name of its package (HST-044, `platform.tools`), so no finding changes.

### 06. Ingress

**ING-036 Acceptance test of the traffic switch.** The first sentence and the conditions of passing stay as they are. One row changes:

| | Row `Arrangement` |
|---|---|
| Present | One server with 2 processor cores; the ingress; application A, which is replaced; application B of another project, which is not. The load comes from a separate machine or network namespace with `20ms` of added latency. Clients do not retry |
| Proposed | One server limited to 2 processor cores, which may be a container with a Docker Engine of its own on a hosted runner (DST-019); the ingress; application A, which is replaced; application B of another project, which is not. The load comes from a separate network namespace on the same machine, or from a separate machine, with `20ms` of added latency, and addresses nothing outside the test environment. Clients do not retry. The result names the image and the kernel of the machine and the versions of the components |

The test runs on the hosted runners of both architectures, over IPv4 and over IPv6, before every release. [Proposal 0001](0001-traffic-switch-by-upstream-file.md) changes another row of the same table; the two changes do not overlap.

### 16. Security

**SEC-014 Programs started by `starshift`.**

| | Wording |
|---|---|
| Present | `starshift` shall find the programs it starts for its own purposes (`ssh`, `docker`, `git`, `sh`) through the `PATH` of the user, shall ignore relative and empty entries of `PATH`, and shall never start a program because it lies in the current directory. |
| Proposed | `starshift` shall find the programs it starts for its own purposes (`ssh`, `docker`, `git`) through the `PATH` of the user, on Linux and on macOS alike, shall ignore relative and empty entries of `PATH`, and shall never start a program because it lies in the current directory. The shell of hook entries and of secret commands is the fixed path `/bin/sh` ([13-hooks.md](../spec/13-hooks.md), HKS-005; [12-secrets.md](../spec/12-secrets.md), SCT-004) and is not searched for. |

The present wording contradicts HKS-005, SCT-004 and DST-017, which name `/bin/sh`. The code uses the fixed path (`internal/hook/command.go`, `internal/secret/command.go`).

**SEC-026 Files on the operator machine.**

| | Row of the table |
|---|---|
| Present | A private directory for each invocation, with an unpredictable name, under `$XDG_RUNTIME_DIR/starshift/` or, where that variable names no usable directory, under the temporary directory of the system |
| Proposed | A private directory for each invocation, with an unpredictable name, under `$XDG_RUNTIME_DIR/starshift/` or, where that variable names no usable directory, as on macOS by default, under the directory that `TMPDIR` names, otherwise under `/tmp` |

**SEC-027 Tested security properties.**

| | Wording |
|---|---|
| Present | Each property of the table shall be covered by automated tests that run for every change to `starshift`. A release shall not be published while one of these tests fails. |
| Proposed | Each property of the table shall be covered by automated tests that run for every change to `starshift`, on Linux on amd64 and on arm64; a test that needs real components runs with the integration tests of every change and, in its complete form, in the suites of DST-019 before every release. The tests of the properties that concern the operator machine alone shall also run on macOS before every release. A release shall not be published while one of these tests fails. |

| Property | Present test | Proposed test |
|---|---|---|
| Static commands execute nothing (SEC-010) | Hostile configurations and templates under a trace of processes, files and sockets; a structural check that the code of static commands cannot reach the code that starts programs or opens connections | Hostile configurations and templates under a trace of processes, files and sockets, which runs on Linux; a structural check, valid for every platform because it examines the source, that the code of static commands cannot reach the code that starts programs or opens connections |
| No privilege elevation, no daemon configuration (SEC-008) | Recording of elevation programs and a checksum of the daemon configuration across the acceptance suite | Recording of elevation programs and a checksum of the daemon configuration across the container suite and the host suite (DST-019) |

**SEC-032 Fuzzing.**

| | Wording |
|---|---|
| Present | Every input that once caused a failure shall be kept as a regression test. |
| Proposed | Every input that once caused a failure shall be kept as a regression test, which runs on every platform of DST-001; the fuzzing itself runs on Linux. |

### 00. Overview

The overview has no requirements. Two rows of its section 10 follow the amendments:

| Present row | Proposed row |
|---|---|
| Operator machine / Linux / DST-020 | Operator machine / Linux on amd64 or arm64, or macOS on arm64 in its newest major version / DST-020 |
| Server / Bash 4.0 or later, `flock` of util-linux, `sync` of GNU coreutils 8.24 or later / HST-037 | Server / Bash 4.0 or later, `flock` of util-linux, `sync` of GNU coreutils 8.24 or later or of the core utilities that a Tier 1 distribution ships in their place / HST-037 |

### 18. Deferred and excluded

| | Wording of the introduction |
|---|---|
| Present | The first two rows of the deferred subjects stand apart from that order: they are the first work planned after Release 1. |
| Proposed | The first row of the deferred subjects stands apart from that order; it has no date. |

Rows of section 1:

| Change | Subject | In Release 1 | See |
|---|---|---|---|
| Removed | macOS as a platform of the operator machine, with installation through Homebrew | | |
| Changed, present | Windows as a platform of the operator machine | No Windows binary is published. | [17](../spec/17-distribution-and-compatibility.md) (DST-020) |
| Changed, proposed | Native Windows as a platform of the operator machine, on amd64 and arm64 | No Windows binary is published. The Linux binary is used in WSL2, which is no build target and has no tests of its own. | [17](../spec/17-distribution-and-compatibility.md) (DST-020) |
| Changed, present | Installation of Docker Engine by `server setup` on RPM-based distributions | On a platform outside Tier 1, Docker Engine is installed by the means of the platform. | [02](../spec/02-servers-and-ssh.md) (HST-045) |
| Changed, proposed | Installation of Docker Engine by `server setup` on RPM-based distributions, and servers with SELinux as a tested configuration | On a platform outside Tier 1, Docker Engine is installed by the means of the platform. A server that meets the prerequisites is not refused. | [02](../spec/02-servers-and-ssh.md) (HST-045), [17](../spec/17-distribution-and-compatibility.md) (DST-019) |
| Changed, present | A package repository for Debian and Ubuntu | The `.deb` packages published with every release are installed. | [17](../spec/17-distribution-and-compatibility.md) (DST-013) |
| Changed, proposed | Signed APT and RPM repositories of the project | The `.deb` and `.rpm` packages published with every release are installed. | [17](../spec/17-distribution-and-compatibility.md) (DST-013, DST-042) |
| Added | Container images of `starshift` itself, for several architectures | No image of the tool is published. A CI job installs the binary by a method of DST-010. | [17](../spec/17-distribution-and-compatibility.md) (DST-010) |
| Added | WinGet and further package managers | The methods of DST-010 are the only ones. | [17](../spec/17-distribution-and-compatibility.md) (DST-010) |
| Added | A Developer ID signature and notarisation of the macOS binary | The binary is signed ad hoc by the toolchain. It is installed with Homebrew or by a verified download on the command line. | [17](../spec/17-distribution-and-compatibility.md) (DST-008, DST-041) |

No row is added for Macs with Intel processors: DST-001 names arm64 as the only architecture for macOS. The rows of section 2 stay as they are.

## Test cases

The cases of DST-019, DST-020, DST-041 and DST-042 are written in full. For the other amended requirements the table after them names the cases that change and the kind of cases that are added; their wording is written with the amendment.

### DST-019

| Case | Change | Case in one sentence |
|---|---|---|
| DST-019-1 | Present | The release pipeline publishes nothing before the acceptance suite has passed on Debian 13, Ubuntu 24.04 and Ubuntu 26.04, each on amd64 and arm64. |
| DST-019-1 | Proposed | The release pipeline publishes nothing before the container suite has passed with the userspace of Debian 13, of Ubuntu 24.04 and of Ubuntu 26.04, each on amd64 and on arm64, each with Docker Engine and the ingress image at the minimum and at the newest supported version, and each with a dual-stack server and a server reachable over IPv6 only. |
| DST-019-2 | Unchanged | |
| DST-019-3 | Unchanged | |
| DST-019-4 | New | The release pipeline publishes nothing before the host suite has passed on Ubuntu 24.04 and on Ubuntu 26.04, each on amd64 and on arm64. |
| DST-019-5 | New | On a host of the host suite without Docker Engine: `server check` ends with exit class 7, `server setup --apply --yes` installs the engine and ends with exit class 0, the following `server check` ends with exit class 0 and reports `docker.start_at_boot` with the result `pass` and the state of AppArmor under `docker.security`, and a deployment succeeds. |
| DST-019-6 | New | On the same host with a deployed project: after a restart of the Docker service, the ingress and the containers with a restart policy run again without a command of `starshift`, a container of a service that was stopped on purpose does not run, and `status` reports no drift. |
| DST-019-7 | New | One job of the container suite or of the host suite fails for a release candidate: no artefact is published. |
| DST-019-8 | New | The compatibility matrix and the release notes of a release are compared with the jobs of its release workflow: every Tier 1 combination has exactly one of the three states, a combination for which no job of the host suite passed is not named "verified on a host", and a combination for which no job passed is named "not verified". |
| DST-019-9 | New | In the container suite, two projects on one server with a dual-stack network and one server reachable over IPv6 only: a deployment, a rollback and a traffic switch succeed on each, and the address family of every connection of `starshift` is the one that the server offers. |

### DST-020

| Case | Change | Case in one sentence |
|---|---|---|
| DST-020-1 | Present | The release pipeline publishes nothing before the test suite for the operator machine has passed on every Tier 1 platform. |
| DST-020-1 | Proposed | The release pipeline publishes nothing before the test suite for the operator machine has passed natively on Ubuntu 24.04 and Ubuntu 26.04, each on amd64 and on arm64, natively on macOS on arm64 within the scope of its row, and in containers with the userspace of Debian 13 on amd64 and on arm64 and of Arch Linux on amd64. |
| DST-020-2 | Present | The assets of a published release are listed: no artefact for macOS or Windows is among them. |
| DST-020-2 | Proposed | The assets of a published release are listed: the archive for macOS on arm64 is among them, and no artefact for Windows and none for macOS on amd64. |
| DST-020-3 | New | On the macOS runner, with the binary of the release archive, downloaded on the command line and verified as DST-008 states: `starshift version`, `starshift config validate` on a valid configuration and `starshift completion zsh` end with exit class 0. |
| DST-020-4 | New | On the macOS runner, with all outgoing connections of the job recorded: no test opens a connection to an address outside the runner. |
| DST-020-5 | New | On the macOS runner, an invocation that prepares a connection to a server: the runtime directory lies under the directory that `TMPDIR` names, has the mode `0700` and files of mode `0600`, and no longer exists after the invocation; the folders of DST-016 that the invocation created have the mode `0700`. |
| DST-020-6 | New | On the macOS runner, for a project without a registry: `starshift deploy` ends with exit class 4 before any server is contacted and says that delivery through the local registry needs Docker with Buildx on the operator machine. |
| DST-020-7 | New | The documentation of a release names the Linux binary in WSL2 as the way to use `starshift` on Windows, says that WSL2 is no build target and has no tests of its own, and states that a secret file of a project on the Windows drive is refused with `secret.file_permissions`. |
| DST-020-8 | New | The compatibility matrix of a release gives the tested version of macOS and states that deployment, build and delivery through the local registry are verified on Linux only. |

If an SSH server can be started on the loopback address of the macOS runner (Facts not established, 4), one more case is added: `server check` against it reports `ssh.connection`, `ssh.host_key`, `ssh.authentication` and `ssh.sessions` with the result `pass` and `platform.os` with the result `fail`, and ends with exit class 7. Otherwise the handling of the client is tested on macOS without a server, through the configuration that the client reports for the generated file.

### DST-041 and DST-042

| Case | Requirement | Case in one sentence |
|---|---|---|
| DST-041-1 | DST-041 | On the macOS runner, `brew install` with the full name of the formula at the version of the release: `starshift version` prints `<version>`, the SHA-256 checksum of the installed binary equals that of the binary in the release archive, and completion works in Zsh. |
| DST-041-2 | DST-041 | The checksum in the formula is changed by one character: the installation stops with a checksum error and installs nothing. |
| DST-041-3 | DST-041 | The formula of a release is searched for steps that remove or change an extended attribute, a signature or a security setting: none is found; and the installed binary carries no quarantine attribute that such a step would have had to remove. |
| DST-042-1 | DST-042 | In a container of each RPM-based distribution that the documentation names, a verified package is installed with the package manager of the distribution and without an option that skips a check: `starshift version` prints `<version>`, and the OpenSSH client is installed as a dependency if it was missing. |
| DST-042-2 | DST-042 | The package of the previous release is installed and then the package of the release: the version is the new one; after removal with the package manager its files are gone, and no package source, service or user is left behind. |

### Other amended requirements

| Requirement | Cases that change | Kind of cases that are added |
|---|---|---|
| DST-001 | DST-001-2: the start time is the median that the requirement states. DST-001-3: the allowed list is empty for Linux and the list of the requirement for macOS | The macOS binary of the archive starts on the macOS runner and carries the ad hoc signature of the toolchain |
| DST-002 | DST-002-1: "for the tier reached" is dropped | None |
| DST-005, DST-007 | DST-005-1 and DST-007-2 name Linux amd64 | The same case for the archive of macOS on arm64 |
| DST-008 | DST-008-1: on a clean workstation of each platform of DST-001 | The documentation holds no command that removes an extended attribute, switches off Gatekeeper or skips a signature check of a package manager; on the macOS runner the archive that was downloaded with `curl` carries no quarantine attribute and its binary starts |
| DST-010 | DST-010-1: unchanged wording, now for five methods | None |
| DST-011 | None | DST-011-1 on macOS |
| DST-014 | DST-014-1 and DST-014-2 are removed with the requirement | None |
| DST-016 | DST-016-1: also on macOS | With `XDG_RUNTIME_DIR` unset and `TMPDIR` set, the runtime directory lies under `TMPDIR` |
| DST-017 | None | The case DST-020-6 covers the row on the local registry on macOS |
| DST-021 | DST-021-1: the container suite for the components of a server, the suite for the operator machine for the client and Buildx | None |
| DST-022 | None | The matrix gives the state of verification of every Tier 1 platform |
| DST-035 | DST-035-1: a fresh host of the host suite in place of "a fresh Debian 13 server", a name that resolves inside the test environment, and a certificate from the certificate authority of the test environment | None |
| DST-040 | None | The release notes hold the item on the states of verification |
| HST-009 | None | On the macOS runner the client that the system ships passes the version check |
| HST-011 | HST-011-2: also on macOS | The case of DST-016 on `TMPDIR` |
| HST-017 | None | With a runtime directory whose path has 90 bytes, the shared connection is established |
| HST-037 | None | Every fixed script runs on a server with the userspace of Ubuntu 26.04 LTS and gives the results that it gives with GNU coreutils; a server with Bash 4.0 and GNU coreutils 8.24 passes `platform.tools` and a deployment |
| ING-036 | ING-036-1: the result names the image and the kernel of the machine | The same case on arm64 |
| SEC-014 | None | With an executable file `sh` in a folder that is first on the `PATH`, a hook entry runs under `/bin/sh` and the file is not executed |
| SEC-026 | SEC-026-2 to SEC-026-5: also on macOS | None |
| SEC-027 | None | The structural check runs on every platform of DST-001 |
| SEC-032 | None | The kept inputs run on macOS |

The cases that name a reboot of a server are remaining decision R-8.

## Test architecture

### Foundation

The existing layers stay, and nothing of them is replaced or thinned: unit tests, the model server with deterministic fault injection at every step boundary, contract tests, integration tests and acceptance tests ([plan 0002](../plans/0002-implementation-and-tests.md), "Test levels" and "Fault injection"). This proposal says where and when each layer runs, and it splits the acceptance level into the two suites of DST-019.

### Runners

All jobs use the free standard hosted runners of GitHub for public repositories. No machine is rented, no self-hosted runner is registered and no outside account is used.

| Label | System | Architecture | Use |
|---|---|---|---|
| `ubuntu-24.04` | Ubuntu 24.04 LTS | amd64 | Checks, integration, container suite, host suite, release build |
| `ubuntu-26.04` | Ubuntu 26.04 LTS | amd64 | Host suite, native tests of the operator machine |
| `ubuntu-24.04-arm` | Ubuntu 24.04 LTS | arm64 | Checks, container suite, host suite |
| `ubuntu-26.04-arm` | Ubuntu 26.04 LTS | arm64 | Host suite, native tests of the operator machine |
| `xcode-27` | macOS 27 | arm64 | Native tests of the operator machine |

The newest major version of macOS on a hosted runner is macOS 27, under the label `xcode-27`. The label `macos-26` runs macOS 26, the previous major version (Facts checked, 3). Which label the gate uses is remaining decision R-4. The labels `-latest` are not used, because they move.

### Layers

| Layer | What it verifies | Against | Runs on | When |
|---|---|---|---|---|
| 1. Unit tests, with the rules on the source code | Pure code: the planner, parsers, formats, the grammar of the command line | Nothing external | `ubuntu-24.04`, `ubuntu-24.04-arm` | Every pull request |
| | | | The five runners above | Release; on demand |
| Fuzzing | Every parser and every producer of input for another interpreter (SEC-032) | Nothing external | `ubuntu-24.04` | Scheduled, nightly; 1 hour for the configuration loader before a release |
| 2. Engine tests with fault injection | The procedures, the locks and the run of a command, interrupted at every step boundary | The model server; the fixed scripts with the real `bash`, `flock` and `sync` | `ubuntu-24.04`, `ubuntu-24.04-arm` | Every pull request, in the sample of today |
| | The complete interruption matrices behind the flag `-full`, pairs of interruptions, and long cases such as STA-026-3 | The same | `ubuntu-24.04` | Scheduled; release; on demand |
| 3. Contract tests | That the model server answers as the real components do | Docker Engine, the OpenSSH server and Caddy in containers | `ubuntu-24.04` | Every pull request, the essential set |
| | | | `ubuntu-24.04`, `ubuntu-24.04-arm` | Release; on demand |
| 4. Integration tests | Commands end to end against one test server | A test server in a container (`internal/testserver`) | `ubuntu-24.04` | Every pull request, the essential set |
| 5a. Acceptance: container suite | The row of DST-019 | Several test servers, a registry and an ACME server in containers | `ubuntu-24.04`, `ubuntu-24.04-arm` | Release; on demand |
| 5b. Acceptance: host suite | The row of DST-019, and the quick start (DST-035) | The runner itself, over SSH on its loopback address | The four Ubuntu runners | Release; on demand |
| 5c. Acceptance: Debian 13 host | The host suite on Debian 13, and a full reboot | A virtual machine with KVM on the runner | `ubuntu-24.04` | Release, as a gate or as a report (R-1); on demand |
| Traffic switch (ING-036) | The acceptance test of the traffic switch | The arrangement of ING-036 in containers | `ubuntu-24.04` | Pull requests that change the ingress, in the short form of today |
| | The full test with 100 switches | The same | `ubuntu-24.04`, `ubuntu-24.04-arm`, each over IPv4 and over IPv6 | Release; on demand |
| Operator machine, native | The command line, the static commands, the handling of the client, file modes, folders; on Linux also deployments to test servers | The runner; on Linux, test servers in containers | The five runners above | Release; on demand |
| Operator machine, container userspace | The same on Debian 13 and Arch Linux; the minimum versions of the OpenSSH client and of Buildx | A container with the userspace of the distribution | `ubuntu-24.04`, `ubuntu-24.04-arm` | Release; on demand |
| Cross-compilation | That the three binaries build | The Go toolchain | `ubuntu-24.04` | Every pull request |
| Coverage | A figure in the summary of the job, without a threshold and without an outside service | The unit and engine tests | `ubuntu-24.04` | Every pull request |
| Packages | Installation, upgrade and removal of each package | Containers of the package families; Homebrew on the macOS runner | `ubuntu-24.04`, `ubuntu-24.04-arm`, the macOS runner | Release; on demand |
| Release artefacts | Checksums, the signature, provenance, the bill of materials, the reproducible-build check, and the documented verification steps, on the artefacts that will be published | The artefacts of the release build | `ubuntu-24.04`, a second runner for the rebuild, the macOS runner | Release |

### When

| Occasion | What runs |
|---|---|
| Every pull request | The jobs of `make check` on amd64 and arm64, as today; the essential integration and contract tests in containers on amd64; cross-compilation for the three platforms; the coverage figure |
| Scheduled | The nightly fuzzing and the vulnerability check, as today; the complete interruption matrices behind `-full`; the long cases such as STA-026-3 |
| Before every release, as a mandatory gate | The complete matrix: the native tests on the platforms of the operator machine; the container suite on amd64 and arm64 for every distribution userspace and for the minimum and the newest component versions; the host suite on Ubuntu on amd64 and arm64; the full test of the traffic switch; installation, upgrade and removal of the packages; verification of the real release artefacts |
| On demand | Every suite can be started by hand in GitHub and run locally with a documented command |

The release workflow builds the artefacts once, runs the gate on them and publishes only when every job of the gate has passed. No manual test is part of the gate. The signature of `checksums.txt` is made in the release workflow itself, so that the identity of DST-004 stays the one that users verify.

Local commands, with names that are fixed when the work is done: `make check` and `make integration` exist; the container suite, the full interruption matrices, the full test of the traffic switch and the package tests each get a target. The host suite changes the machine that it runs on. Locally it runs only in a disposable virtual machine, and it refuses to start unless a variable says that the machine is disposable.

### Matrices

| Matrix | Dimensions | Jobs |
|---|---|---|
| Checks of a pull request | Architecture: amd64, arm64 | 2 |
| Integration of a pull request | amd64; Docker Engine at the minimum and at the newest version inside one job | 1 |
| Container suite | Architecture (2) × userspace of the server: Debian 13, Ubuntu 24.04, Ubuntu 26.04 (3) × components: minimum, newest (2). Each job uses IPv4, IPv6-only and dual-stack networks | 12 |
| Minimum tools of a server | Architecture (2), with Bash 4.0 and GNU coreutils 8.24 | 2 |
| Host suite | The four Ubuntu runners | 4 |
| Debian 13 host | amd64 | 1 |
| Traffic switch, full | Architecture (2) × address family (2), about 75 minutes each | 4 |
| Operator machine, native | The five runners | 5 |
| Operator machine, container userspace | Debian 13 on amd64 and arm64; Arch Linux on amd64; the minimum client versions on amd64 and arm64 | 5 |
| Packages | `.deb`: Debian 13, Ubuntu 24.04, Ubuntu 26.04 on two architectures. `.rpm`: the distributions of R-10 on two architectures. Arch Linux on amd64. Homebrew on macOS | About 12 |
| Release artefacts | The build, the rebuild on another runner, the verification on Linux and on macOS | 4 |

The limits of the free plan are 6 hours for a job, 20 concurrent jobs of which 5 on macOS, and 256 jobs in a matrix (Facts checked, 2). The gate stays inside them.

### The two kinds of tests against real components

**1. In containers on a Linux runner.** This is what `internal/testserver` is today, widened:

- several independent servers, each a privileged container with an SSH server and a Docker Engine of its own;
- the userspace of each Tier 1 distribution (today only Debian 13);
- the minimum and the newest supported version of Docker Engine and of the ingress image;
- IPv4, IPv6 and dual-stack networks between the servers and the operator machine;
- a local registry and a local ACME server, for which Pebble is the candidate (F-371);
- deployments, rollback, the traffic switch under load with counted failures, recovery after an interruption, locks, secrets, hooks and several projects on one server.

**2. Natively on the runner itself.** The runner is a real Ubuntu virtual machine on which the job has administrative rights (Facts checked, 1). No nested virtualisation is needed.

- The job first removes the Docker Engine that the image carries: the packages `docker-ce`, `docker-ce-cli` and `containerd.io` from the repository of Docker, in version 28.0.4 on Ubuntu 24.04 and 29.4.2 on Ubuntu 26.04, both below the minimum of HST-033 (Facts checked, 5), and any package that conflicts with the installation (HST-045).
- `server setup` then installs Docker Engine on the host.
- The suite tests systemd and the life of the Docker service, the restart of the daemon and what survives it, AppArmor where the image has it active, a firewall on the host, the modes and owners of the state directory, and `server check`.
- The server is reached over SSH on the loopback address of the runner. The image descriptions do not name an SSH server (Facts not established, 2), so the job installs or starts one as needed.

**Debian 13.** GitHub offers no hosted runner with Debian. Its userspace is tested in containers. For its host level, a further job starts a virtual machine with KVM on an amd64 runner, from the cloud image that Debian publishes, and runs the host suite in it. A virtual machine can also be rebooted, which a runner cannot. GitHub states: "While nested virtualization is technically possible while using runners, it is not officially supported. Any use of nested VMs is experimental and done at your own risk, we offer no guarantees regarding stability, performance, or compatibility." It announced hardware acceleration for its Linux runners on 2 April 2024. No statement of GitHub on KVM on the arm64 runners was found (Facts checked, 4; Facts not established, 1). Whether this job is a gate is remaining decision R-1.

**macOS.** The runner has no Docker and no nested virtualisation (Facts checked, 4 and 6). Natively the tests cover the command line, the static commands, the handling of the OpenSSH client, file modes and folders. Deployment itself is verified on Linux only. No test on macOS connects to anything outside its runner. Tests that run the fixed scripts of servers locally need Bash 4 and `flock`; the image carries Bash 3.2 and names no `flock`. These tests stay Linux-only, because a server is always Linux.

### Rules for the hosted runners

The rules of [plan 0002](../plans/0002-implementation-and-tests.md), "Use of the hosted runners", stay:

- A job only builds and tests this repository.
- Load is put only on containers inside the runner.
- No connection leaves the runner, except the downloads that the build and the tests need and the results that go to GitHub.
- Nothing probes a machine outside the runner.

One rule of the plan changes: long jobs run on a schedule and before a release, not only on request.

Security of the pipeline, as today: every workflow has the least privilege that it needs; actions are pinned by commit; no secret reaches code of a pull request from a fork; the release workflow is protected, and only an administrator creates a tag `v*`.

### What cannot be tested on hosted runners

Each point is deferred. None is replaced by a manual duty.

| Not testable | What is tested in its place | State in the documents |
|---|---|---|
| A full reboot of a host | The restart of the Docker service on the host, and the stop and start of a test server. A reboot of the virtual machine of the Debian job, if that job runs (R-1, R-8) | Not verified, apart from that job |
| Connectivity over the public IPv6 internet | IPv6 and IPv6-only networks inside the runner | Not verified |
| Issuance by a public certificate authority | Issuance by an ACME server inside the test environment | Not verified |
| The host level of Debian on arm64 | The userspace of Debian in a container on arm64 | Verified in a container userspace |
| The host level of Debian on amd64, unless the job of R-1 passes | The same on amd64 | Verified in a container userspace |
| Kernels other than the one of the runner image | Both Ubuntu images run a kernel 7.0 of the cloud provider (Facts checked, 5) | Stated with the kernel version in the compatibility matrix |
| On macOS: deployment, build, delivery through the local registry | The same on Linux | Verified on Linux only; [known issue 4](../known-issues.md) stays open |
| Versions of macOS other than the one of the runner image; hardware keys (F-052) | None | Not verified |
| WSL2 | None | No tests of its own, by decision |
| Arch Linux on arm64 | None | Tier 2 |
| A load generator on a separate machine (ING-036) | A separate network namespace on the same runner | Stated in the result of the test |

## Effect on the plans and on other documents

Nothing below is edited by this proposal.

**[Plan 0001](../plans/0001-first-release.md) would gain or change:**

- Step 5 includes the port to macOS on arm64 and the distribution of this proposal.
- Step 6: the complete matrix of this proposal is the gate of every release, beside the gate on the traffic switch.
- Step 7 no longer names macOS. Windows has no date and is not "the first work after the release".
- "Repository settings": a repository for the Homebrew tap; an account and a key for the Arch User Repository; an environment for the two publishing credentials of the release workflow, with access for tags `v*` only; the allowed actions of the release workflow.
- "Project": the check of the name also covers Homebrew and the RPM-based distributions.

**[Plan 0002](../plans/0002-implementation-and-tests.md) would gain these work packages:**

1. Port to macOS: the build for `darwin/arm64` in the checks of a pull request; the folders, `TMPDIR` and the socket name; process groups and signals; the tests that need Bash 4 and `flock` marked as Linux-only; the native job on the macOS runner; a probe for an SSH server on its loopback address.
2. Test server: images with the userspace of Ubuntu 24.04 and Ubuntu 26.04; an image with Bash 4.0 and GNU coreutils 8.24; several servers in one test; IPv4, IPv6-only and dual-stack networks; a local registry; a local ACME server.
3. Container suite: the scenarios of DST-019 on that base.
4. Host suite: removal of the Docker Engine of the image, an account and an SSH server, `server setup --apply`, systemd, the restart of the daemon, AppArmor, a firewall, the state directory, `server check`, the quick start.
5. Debian 13 host: a probe for KVM on the amd64 runner, then the job.
6. Traffic switch: the full test on both architectures and both address families, with HTTP/3.
7. Workflow of a pull request: the integration job (the branch `ci/integration-job` holds it), cross-compilation, the coverage figure.
8. Scheduled workflow: the matrices behind `-full`, pairs of interruptions, STA-026-3.
9. Release workflow, as a change of its own: the build, archives, `.deb` and `.rpm` packages, checksums, the signature, the bill of materials, provenance, the reproducible-build check, a draft release that is published after the gate, the definition for the Arch User Repository, the Homebrew formula.
10. Package tests and the tests of the release artefacts.
11. Documentation: installation on each platform, the page on WSL2, the statement on Gatekeeper, the compatibility matrix with the three states, the form of the release notes.

Its section "Test levels" would name the two suites at level 5 in place of "real machines of each Tier 1 distribution". Its sections "Acceptance suite on the Tier 1 platforms" and "Use of the hosted runners" would follow this proposal. Milestone M12 would name the suites in place of "the acceptance suite has run on the Tier 1 platforms"; where the requirements of distribution belong depends on R-7.

**Other documents:**

- [docs/README.md](../README.md): 685 requirements, 41 of them in document 17.
- [docs/design/assumptions.md](../design/assumptions.md): new entries for the facts of this proposal; F-477 and F-478 are brought up to date (the label of macOS 27, the Docker packages of the images); F-052, F-053 and F-613 keep their open points.
- [docs/known-issues.md](../known-issues.md), entry 4: macOS is a platform of Release 1, and the entry stays "not verified".
- Decisions [0004](../decisions/0004-go-and-one-static-binary-per-platform.md) and [0018](../decisions/0018-keyless-signing-of-release-artefacts.md): one sentence each, on macOS and on the container image.
- A limit of an external component is described as a fact with its source, in the assumptions and the known issues, and never in a help text.

## Open decisions that this proposal settles

| No. | Question | Answer of this proposal |
|---|---|---|
| D-008 | How does the acceptance suite run without rented machines? | Option b, widened: containers of the distributions on the hosted runners, with the amendment of DST-019 that says so; in addition the runner itself as a real Ubuntu host. Option a, a virtual machine, is used for Debian 13 on amd64 only, as R-1 decides. Option c, tests by hand, is not chosen |
| D-037 | Shall the integration tests run on every pull request? | a: yes, the essential set on amd64 |
| D-136 | Case STA-026-3 takes about two hours | a: the case runs in the scheduled run, and its reduced form on every pull request |
| D-183 | What was not tested for the setup script | The host suite tests arm64, an init system that starts and enables the service, the raising of rights by the account, AppArmor and a firewall. The container suite tests Bash 4.0 and GNU coreutils 8.24, and a relayed socket can be arranged in one of its test servers. A real network file system is tried in the host suite; whether the kernel of the runner offers one was not established. The entry is settled when these tests exist |
| D-164 | HST-037 names GNU coreutils; Ubuntu 26.04 ships another implementation | Not settled by itself. The amendment of HST-037 above is written for option a, and this proposal gives that option its test: every fixed script runs on Ubuntu 26.04 in the container suite and on the runners with Ubuntu 26.04 |

Not touched: D-010 (the record for the Go client of the Moby project), D-042 (the scope of the rule on Docker access; the recommendation of R-3 fits its option a), D-076 (the mechanism of the traffic switch; proposal 0001) and D-157 (the default images and the address of the certificate authority).

Related and not settled: D-233 (a time measured under the load of other work), which R-11 meets again on shared runners, and D-201 (descriptors that a child process inherits), which names the runners.

## Remaining decisions for the maintainer

| No. | Question | Options | Recommendation |
|---|---|---|---|
| R-1 | Is the job with a Debian 13 virtual machine on the amd64 runner a mandatory gate of a release, or does it run and report without blocking? | a: a gate. Debian 13 on amd64 is then "verified on a host" in every release. A release then depends on a function that GitHub does not support officially: when KVM is missing on the runner or the job breaks through a change of the image, no release can be published until the job is repaired or DST-019 is amended. b: it runs before every release and reports. A failure does not block; a release in which the job did not pass names Debian 13 as "verified in a container userspace". A defect of `starshift` that the job shows still blocks, as every defect on a Tier 1 platform does | b |
| R-2 | Is the macOS binary signed with a Developer ID and notarised later? | a: no; Homebrew and the verified download on the command line stay the two ways. b: yes. This needs a membership in the developer programme of Apple at 99 US dollars for each year, a Developer ID certificate and a key for the notary service as secrets of the release workflow, and an amendment of DST-004, which says today that the project holds no long-lived signing key. A download through a browser then starts, and a cask becomes possible. c: decide after the first release, from what users report | a for Release 1, then c |
| R-3 | Shall the tests use a library for containers? | a: no; the helper of the project stays. b: yes, where a concrete need appears. Reasons for a: `internal/testserver` is about 440 lines, starts the `docker` program with an argument slice, and does what the suites need (an image built with a given engine version, a privileged container, pause and resume, removal by a name prefix). The module has three direct dependencies, and a library would add a large tree of modules to it, each subject to the licence rule of SEC-030, to the check of new dependencies in every pull request and to the vulnerability check | a, unless a concrete need appears |
| R-4 | Which label is the gate for macOS? | a: `xcode-27`, which runs macOS 27, the newest major version. b: `macos-26`, the previous major version, which contradicts "the newest major version only". c: `xcode-27` as the gate, and `macos-26` as a job that reports without blocking for as long as GitHub offers it | c |
| R-5 | Which form has the Homebrew package, and where is the tap? | a: a formula, written by the release workflow from a template, in a repository `brmnl/homebrew-tap`, installed with `brew install brmnl/tap/starshift`. b: a cask from the generator of GoReleaser. Homebrew quarantines what a cask downloads, so the binary does not start without notarisation, unless a hook removes the attribute, which bypasses a protection of macOS. c: no Homebrew until R-2 is answered with b | a |
| R-6 | Which folders does `starshift` use on macOS? | a: the folders of DST-016 as on Linux (`~/.local/state/starshift/`, `~/.cache/starshift/`, the XDG variables where a user sets them, and `TMPDIR` for the runtime directory). This is what the code does today, and one rule and one documentation serve both systems. b: the folders of macOS (`~/Library/Application Support/starshift/`, `~/Library/Caches/starshift/`, `~/Library/Logs/starshift/`). This changes DST-016, SEC-026 and CLI-034 further and adds a second set of paths to every document | a |
| R-7 | "All of the distribution is Release 1": do the requirements of distribution keep their tier lines? | a: yes. DST-001 to DST-004 and DST-008 to DST-011 stay `Core` and stay in milestone M12, so the release workflow with archives, checksums and the signature is built early; DST-005, DST-006, DST-012, DST-013, DST-041 and DST-042 are `Release 1`. Only "for the tier reached" and the column `Tier` of DST-002 go. b: every requirement of sections 1 and 2 of document 17 gets the tier `Release 1`; milestone M12 and the list of Core requirements lose them | a |
| R-8 | Ten cases name a reboot of a server: SVC-025-1, SVC-025-3, SVC-025-5, SVC-025-6, SVC-028-2, SVC-029-3, DAT-007-5, DAT-017-3, SCT-021-1 and SCT-025-2. How are they verified? | a: by a restart of the Docker service in the host suite and by the stop and start of a test server in the container suite; the cases say so, and a reboot is listed as not verified. b: by a reboot of the virtual machine of the Debian job, which makes that job a gate (R-1, a). c: a in every release, and b in addition whenever the Debian job runs | c |
| R-9 | Does the complete matrix also run on a schedule, without publishing? | a: once a week, so that a defect on macOS, on Ubuntu 26.04 or in the host suite is found before a release is due. b: only before a release and on demand, as decided for the gate | a |
| R-10 | Which distributions are named for the client packages beyond Debian and Ubuntu? | a: `.rpm`: the current release of Fedora and one distribution that is compatible with Enterprise Linux 10, each tested in a container and named in DST-020 as verified in a container userspace. Arch Linux on arm64 moves to Tier 2, because no official container image exists for it. b: as a, and Arch Linux on arm64 stays Tier 1 with the state "not verified". c: no distribution is named for `.rpm`; the package is tested in one container and offered without a statement | a |
| R-11 | How is the start time of DST-001 measured on shared runners? | a: as the median of 20 starts after one start that is not counted, on the runner of each platform, as the amendment above states. b: as processor time, as D-233 proposes for another bound. c: the limit applies to Linux only | a |

## Alternatives considered

| Alternative | Why not |
|---|---|
| Rented machines of each Tier 1 distribution | They need an account outside GitHub, a credential in the pipeline and connections from a runner to an outside machine, which the rules for the hosted runners exclude. They cost money for as long as the project exists, and a contributor cannot run the same tests. |
| Manual acceptance on machines of the maintainer before a release | A release would then depend on one person and on machines that nobody else can inspect. The result cannot be repeated or audited, and a release under time pressure would skip it. The gate is automatic or it is no gate. |
| Native Windows now | SSH, the shell of hook entries and secret commands, file modes and process groups all differ on Windows. The port would change the architecture of the transport and of the checks of file modes, and it would need a third set of tests. WSL2 gives users of Windows the Linux binary today. |
| A virtual machine for every platform, with KVM | GitHub does not support nested virtualisation officially, and no statement covers the arm64 runners. A gate on it for every platform would stake every release on that. It is used for one platform that has no other way, and R-1 asks whether even that blocks. |
| Containers only, without the host suite | Nothing would test the installation by `server setup` under a real init system, the restart of the daemon, AppArmor or a firewall. Open decision D-183 lists exactly these as not tested. |
| A cask with a hook that removes the quarantine attribute | It bypasses a protection of macOS on the machine of every user (Facts checked, 11). |
| A coverage threshold or a coverage service | A threshold invites tests that raise a number. Requirement coverage is already enforced through the list that only shrinks ([decision 0021](../decisions/0021-requirement-coverage-through-a-list-that-only-shrinks.md)). A service is an outside account. |

## Risks and limits

- **Debian 13 is the first platform of the quick start and has no host test that is sure to run.** Its installation by `server setup` under systemd, its kernel 6.12 and its AppArmor profiles are verified only when the job of R-1 passes, and never on arm64.
- **One kernel.** Every container test and every host test on Ubuntu runs on the kernel of the runner image, a kernel 7.0 of the cloud provider on both Ubuntu versions. The kernels that the distributions install by default are not tested.
- **AppArmor in containers.** The container suite does not verify the confinement of containers by AppArmor. Only the host suite does, and only where the image has AppArmor active, which the image descriptions do not state.
- **macOS.** A deployment from a Mac is never run before a release. The parts that differ from Linux there are few (the OpenSSH client of Apple, folders, the Docker product of the user), and delivery through the local registry on macOS stays unverified ([known issue 4](../known-issues.md)). The toolchain documents builders up to macOS 26; no statement on macOS 27 was found (Facts not established, 10).
- **The newest major version of macOS on a runner depends on GitHub.** macOS 27 was released on 14 September 2026, and its runner image became generally available on 15 October 2026 under a label that is named after Xcode. For some weeks after a new major version, "the newest major version only" cannot be tested.
- **The runner images change.** The Docker packages, the kernel and the labels of this proposal are those of 31 December 2026. A change of an image can break the host suite without a change of `starshift`. The suite records what it found, and the facts are entries of the assumptions that are checked again before each release.
- **Hosted runners are shared.** Measured times vary. The test of the traffic switch counts failures and does not measure speed, but its load of 310 requests for each second shares 4 processors with the server and the applications.
- **Excessive usage.** The terms of GitHub allow hosted runners for the testing of the project and restrict excessive usage in public repositories. The gate has about 50 jobs and some hours of runner time for each release; a weekly run (R-9) adds the same each week.
- **Two publishing credentials.** The release workflow needs a key for the Arch User Repository and a credential for the tap. They are the only long-lived secrets of the pipeline. Neither signs an artefact.
- **Unsigned packages.** The `.deb` and `.rpm` packages carry no signature of a package key; their integrity comes from the signed checksum file. A user who installs a package without verifying it first has only the transport security of the download.
- **A formula in a tap of the project** is unsupported by Homebrew itself, as every third-party tap is, and a user has to trust it explicitly (Facts checked, 11).
- **WSL2** has no tests. A defect there is found by users.

## Facts checked

All were checked on 31 December 2026. The entries become facts of [docs/design/assumptions.md](../design/assumptions.md) when the amendments are made.

| No. | Fact | Source |
|---|---|---|
| 1 | "Use of the standard GitHub-hosted runners is free and unlimited on public repositories." The standard runners for public repositories have these labels. Linux x64, 4 processors, 16 GB of memory, 14 GB of storage: `ubuntu-latest`, `ubuntu-24.04`, `ubuntu-22.04`, `ubuntu-26.04`. Linux arm64, the same size: `ubuntu-24.04-arm`, `ubuntu-22.04-arm`, `ubuntu-26.04-arm`. macOS arm64, 3 processors (M1), 7 GB, 14 GB: `macos-latest`, `macos-15`, `macos-26`, `xcode-27`. "The Linux and macOS virtual machines both run using passwordless `sudo`." Each hosted runner, single-processor runners excepted, "is a new virtual machine (VM) hosted by GitHub" | https://docs.github.com/en/actions/reference/runners/github-hosted-runners ; https://docs.github.com/en/actions/concepts/runners/github-hosted-runners |
| 2 | Limits of the free plan: 6 hours for a job; 20 concurrent jobs, of which 5 on macOS; 256 jobs in a matrix | https://docs.github.com/en/actions/reference/limits |
| 3 | The image "macOS 26 Arm64" has the labels `macos-latest` and `macos-26` and runs macOS 26.7.3 (image 20261215.0569.1). The image "Xcode 27" has the labels `xcode-27` and `xcode-27-xlarge`; its description is titled "macOS 27" and names macOS 27.0.1 (image 20261216.0451.1). GitHub states that this image "runs on macOS 27", on arm64 only, and that it is generally available since 15 October 2026. No label `macos-27` is listed. The image "Ubuntu 26.04" has the labels `ubuntu-latest` and `ubuntu-26.04` | https://github.com/actions/runner-images (README; `images/macos/macos-26-arm64-Readme.md`; `images/macos/xcode-27-arm64-Readme.md`) ; https://github.blog/changelog/2026-10-15-xcode-27-runner-image-generally-available |
| 4 | "While nested virtualization is technically possible while using runners, it is not officially supported. Any use of nested VMs is experimental and done at your own risk, we offer no guarantees regarding stability, performance, or compatibility." On 2 April 2024 GitHub announced hardware acceleration for its Linux runners with 2 processors, earlier limited to larger runners; a job adds the user of the runner to the group of `/dev/kvm` by a udev rule. For macOS on arm64: "Nested-virtualization is not supported due to the limitation of Apple's Virtualization Framework." | https://docs.github.com/en/actions/concepts/runners/github-hosted-runners ; https://github.blog/changelog/2024-04-02-github-actions-hardware-accelerated-android-virtualization-now-available/ ; https://docs.github.com/en/actions/reference/runners/github-hosted-runners |
| 5 | Ubuntu 24.04 image, amd64 (20261129.29.1) and arm64 (20261213.212.1): Ubuntu 24.04.5 LTS, kernel 7.0.0-1020-azure, systemd 255.4, Docker Client and Server 28.0.4, Buildx 0.39.1, Bash 5.2.21, the packages `openssh-client`, `ssh`, `sshpass` and `coreutils` 9.4. Ubuntu 26.04 image, amd64 (20261214.36.1) and arm64 (20261213.214.1): Ubuntu 26.04.1 LTS, kernel 7.0.0-1024-azure, systemd 259.9, Docker Client and Server 29.4.2, Buildx 0.39.1, Bash 5.3.9, the same SSH packages, `coreutils` 9.5-1ubuntu2+0.0.0~ubuntu25. Both carry Podman, Buildah and Skopeo. The images install `docker-ce`, `docker-ce-cli` and `containerd.io` from `download.docker.com` at the version of the toolset, enable `docker.service`, and remove the package source and its key at the end of the build | https://github.com/actions/runner-images (`images/ubuntu/Ubuntu2404-Readme.md`, `Ubuntu2404-Arm64-Readme.md`, `Ubuntu2604-Readme.md`, `Ubuntu2604-Arm64-Readme.md`; `images/ubuntu/toolsets/toolset-2404.json`, `toolset-2604.json`; `images/ubuntu/scripts/build/install-docker.sh`) |
| 6 | The macOS 26 image and the macOS 27 image carry Bash 3.2.57, Homebrew 7.0.21, Git 2.56.1, the GitHub CLI 2.107.0 and Go 1.27.5 among the cached tools. Their descriptions name no Docker, no Colima, no Podman, no `flock`, no GNU coreutils and no cosign | The two image descriptions of fact 3 |
| 7 | The newest source of the OpenSSH package that Apple has published (tag `OpenSSH-354.120.2`, 5 June 2026) defines the version `OpenSSH_10.2` with the suffix `p1`, above the minimum 8.9 of HST-009 | https://github.com/apple-oss-distributions/OpenSSH (`openssh/version.h` at that tag) |
| 8 | Go 1.27 needs macOS 13 or later and a Linux kernel 3.2 or later. "`libSystem` is now used when making syscalls on Darwin" (Go 1.12; F-425, F-426) | https://go.dev/wiki/MinimumRequirements ; https://go.dev/doc/go1.12 |
| 9 | The binary of this repository, built on Linux with Go 1.27.5, `GOOS=darwin GOARCH=arm64 CGO_ENABLED=0` and `-trimpath`, has 9.4 MB, imports `/usr/lib/libSystem.B.dylib` and `/usr/lib/libresolv.9.dylib` and no other library, and holds a code signature. The toolchain signs Mach-O files ad hoc: "Package codesign provides basic functionalities for ad-hoc code signing of Mach-O files." | Observation on the commit `0e46135`, read with `debug/macho` ; https://pkg.go.dev/cmd/internal/codesign |
| 10 | Gatekeeper "verifies that the software is from an identified developer", that it "is notarized by Apple to be free of known malicious content" and that it "hasn't been altered", and requests "user approval before opening downloaded software for the first time". "Gatekeeper checks the developer identity, notarisation ticket and signature when quarantined software is first opened or installed." | https://support.apple.com/guide/security/gatekeeper-and-runtime-protection-sec5599b66df/web ; https://docs.brew.sh/Homebrew-Security-and-Supply-Chain |
| 11 | "Homebrew applies macOS quarantine attributes to Cask downloads so Gatekeeper performs these checks instead of Homebrew bypassing them." Homebrew "deprecates, disables and eventually removes casks that fail Gatekeeper checks" in its own repository. "Homebrew only builds and supports bottles for `homebrew/core`, and casks for `homebrew/cask`; third-party taps are unsupported." Since Homebrew 6.0.0 a tap that is not official needs explicit trust; `brew install user/repository/formula` trusts only that formula. GoReleaser: "Casks are supposed to be signed, even if they are coming from a tap"; its example hook removes `com.apple.quarantine` with `xattr`, and the page says that this "bypasses macOS security". Its formula generator is "Deprecated in v2.10" | https://docs.brew.sh/Homebrew-Security-and-Supply-Chain ; https://docs.brew.sh/Tap-Trust ; https://goreleaser.com/customization/homebrew_casks/ ; https://goreleaser.com/customization/homebrew_formulas/ |
| 12 | "The Apple Developer Program is 99 USD per membership year, or in local currency where available." GoReleaser signs and notarises a binary on any operating system and needs a Developer ID certificate and a key of App Store Connect for it | https://developer.apple.com/programs/whats-included/ ; https://goreleaser.com/customization/notarize/ |
| 13 | The official container image `archlinux` exists for amd64 only | https://hub.docker.com/v2/repositories/library/archlinux/tags/latest |
| 14 | nFPM is "A simple deb, rpm, apk, ipk, arch linux, msi, and msix packager written in Go" with "No Ruby, no tar, no external dependencies". GoReleaser creates a bill of materials for each archive with Syft by default, in SPDX JSON | https://nfpm.goreleaser.com/ ; https://goreleaser.com/customization/sbom/ |
| 15 | Actions may not be used for "any other activity unrelated to the production, testing, deployment, or publication of the software project associated with the repository where GitHub Actions are used". "You may use GitHub-hosted runners in public repositories, but excessive usage may result in the restriction of access" | https://docs.github.com/en/site-policy/github-terms/github-terms-for-additional-products-and-features |
| 16 | macOS 27 was released on 14 September 2026 and supports Macs with Apple Silicon only. This comes from press reports; no page of Apple was read | https://www.macrumors.com/2026/09/14/apple-releases-macos-golden-gate/ (search result only) |

### Facts not established

Each point names the statement of this proposal that depends on it and what settles it.

| No. | Not established | Depends on it | Settled by |
|---|---|---|---|
| 1 | Whether the arm64 runners expose KVM. No statement of GitHub was found | "The host level of Debian on arm64 is not verified" holds either way; a job on arm64 is not proposed | A step that tests for `/dev/kvm` on `ubuntu-24.04-arm` |
| 2 | Whether the Ubuntu images hold a running SSH server. The descriptions list the packages `openssh-client` and `ssh` and no `openssh-server`; the page of the distribution on the package `ssh` could not be read | "The server is reached over SSH on the loopback address of the runner" | The job installs or starts the server; the first run records what it found |
| 3 | Whether AppArmor is active on the Ubuntu images, and which firewall tools they hold. The descriptions name neither | "AppArmor where the image has it active"; the firewall test | The host suite records the state of AppArmor and installs what the firewall test needs |
| 4 | Whether an SSH server can be started on the loopback address of the macOS runner. macOS ships one; no source shows it started on a hosted runner | The further case of DST-020 | A probe job. Without it, the client is tested without a server |
| 5 | The version of the OpenSSH client of macOS 27, and of the macOS 26.7 of the runner. The page of Apple does not link a source tag to a release of macOS; secondary sources name 10.0 and 10.2 | The amendment of HST-009 needs only "8.9 or later", which both meet | The macOS job records the output of `ssh -V` |
| 6 | That a file downloaded with `curl` gets no quarantine attribute. Posts of an engineer of Apple in its developer forums say so; the page itself could not be read, only a search result | "A download on the command line" as a supported way (DST-008) | The case of DST-008 on the macOS runner |
| 7 | That Homebrew does not quarantine the download of a formula. Its documentation states the quarantine for casks only | DST-041 and R-5 | Case DST-041-3 |
| 8 | The form of `TMPDIR` on macOS (a private directory of the user of about 49 bytes) and what `/bin/sh` is there. No page of Apple was read | The reason for HST-017; SEC-014 relies only on the existence of `/bin/sh` | The macOS job records both |
| 9 | Whether `shasum` of macOS accepts `--ignore-missing`, and whether macOS ships `sha256sum` | Step 3 of DST-008 for macOS | The case of DST-008 on the macOS runner |
| 10 | Whether the Go toolchain supports macOS 27. Its wiki names builders "for macOS 12 through macOS 26 as of 2026-03-10"; the image of macOS 27 caches Go 1.27.5 | The gate on `xcode-27` | The first run of the native job |
| 11 | Whether the Ubuntu 26.04 image holds the uutils implementation of the core utilities, as the container image does (F-757). The description names a package `coreutils` 9.5-1ubuntu2+0.0.0~ubuntu25 | Where D-164 is tested on a host | The host suite records `sync --version` |
| 12 | Whether the package managers of the RPM family install a local package without a signature and without an override | DST-042 and its documentation | Case DST-042-1 |
| 13 | Whether the kernel of the runner offers a network file system server and the modules for added latency | The test of a real network file system (D-183); the way the latency of ING-036 is added, which is in the client today | The first run of the host suite |
| 14 | Whether a notarised bare binary can carry its ticket. The page of Apple on notarisation returned no text | Only R-2, option b | Reading that page when R-2 is decided |
