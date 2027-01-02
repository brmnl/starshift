# Compatibility matrix

This page states what a release of `starshift` made from this source supports, and what its release workflow `.github/workflows/release.yml` verifies before the release is published ([DST-022](spec/17-distribution-and-compatibility.md)). The tiers and their commitments are those of [DST-019](spec/17-distribution-and-compatibility.md) for servers and [DST-020](spec/17-distribution-and-compatibility.md) for the operator machine, the machine that runs `starshift`. `starshift version --output json` of a release states the minimum version of Docker Engine, the configuration and state format versions, the schema versions and the lines of the ingress image that it enforces. The release notes of each release give the same table of platforms as the section "Platforms" below, with the state of that release.

Where the specification promises a verification that the release workflow does not run yet, this page says so and names the work of [plan 0002](plans/0002-implementation-and-tests.md) that adds it.

## Components

| Row | Supported | Tested before a release |
|---|---|---|
| Docker Engine on servers | 29.8.2 or later; an older engine is refused ([HST-033](spec/02-servers-and-ssh.md)) | The essential integration tests deploy to test servers with Docker Engine 29.8.2 and 29.10.2, with the userspace of Debian 13, on amd64. The container suite, which tests the minimum and the newest version on every Tier 1 distribution and architecture, does not run for a release yet |
| Ingress image | The repository `ghcr.io/brmnl/starshift-ingress`, line 1, and Caddy 2.11.9 or later ([ING-002](spec/06-ingress.md)) | No job of the release workflow tests an image of the ingress yet, so a release names no precise tag and no digest of a tested image. The checks of every pull request build the image from `caddy/` and run the integration test of the ingress against it |
| OpenSSH client on the operator machine | 8.9 or later ([HST-009](spec/02-servers-and-ssh.md)) | The client of the runner `ubuntu-latest` in the essential integration tests; the job `integration` prints its version, which was 10.2p1 on 31 December 2026 ([F-810](design/assumptions.md)). The minimum version 8.9 is not tested yet. No test on macOS connects to a server |
| Docker and Buildx on the operator machine | Buildx 0.31.0 or later ([IMG-046](spec/03-build-and-images.md)) | Docker and Buildx of the runner `ubuntu-latest` in the essential integration tests; the job `integration` prints their versions. Buildx was 0.39.1 on 31 December 2026 ([F-809](design/assumptions.md)). The minimum version of Buildx is not tested yet |
| Bash and core utilities on servers | Bash 4.0 or later; GNU coreutils 8.24 or later, or the implementation of the core utilities that a Tier 1 distribution ships in its place; `flock` ([HST-037](spec/02-servers-and-ssh.md)) | The unit tests run the fixed scripts with the Bash and the core utilities of the runners `ubuntu-latest` and `ubuntu-26.04-arm`: on 31 December 2026 Bash 5.3.9, `sync` and `date` of uutils coreutils 0.10.0 and `mv` of GNU coreutils 9.7 ([F-811](design/assumptions.md)). The essential integration tests run them on test servers with the userspace of Debian 13, which has GNU coreutils. Bash 4.0 with GNU coreutils 8.24 is not tested yet |
| Configuration format | Version 1 | |
| State format | Version 1, read and written | |
| JSON output | The schemas `config-show/v1`, `config-validate/v1`, `containers/v1`, `doctor/v1`, `error/v1`, `init/v1`, `lock-status/v1`, `operation/v1`, `prune/v1`, `releases/v1`, `remove/v1`, `server-check/v1`, `server-setup/v1`, `server-trust/v1`, `status/v1`, `version/v1` and `volume-remove/v1`, in [reference/schemas/](reference/schemas/) | |

## Platforms

Each platform of Tier 1 has one of three states of verification in a release: "verified on a host", "verified in a container userspace" or "not verified" ([DST-019](spec/17-distribution-and-compatibility.md)). A state is the one that the jobs of the release workflow establish before the release is published, and no other; a test of `internal/tools/release` compares this table with the workflow. A platform that is not verified stays in Tier 1: a defect on it blocks a release.

| Machine | Platform | Architecture | State | What runs before the release is published |
|---|---|---|---|---|
| Server | Debian 13 | amd64 | not verified | The essential integration tests deploy to test servers with its userspace. Neither the container suite nor the host suite runs for a release yet. |
| Server | Debian 13 | arm64 | not verified | No job of the release runs its userspace on arm64. Neither the container suite nor the host suite runs for a release yet. |
| Server | Ubuntu 24.04 LTS | amd64 | not verified | The container suite, which alone verifies this release of Ubuntu, does not run for a release yet. |
| Server | Ubuntu 24.04 LTS | arm64 | not verified | The container suite, which alone verifies this release of Ubuntu, does not run for a release yet. |
| Server | Ubuntu 26.04 LTS | amd64 | not verified | Neither the container suite nor the host suite runs for a release yet. |
| Server | Ubuntu 26.04 LTS | arm64 | not verified | Neither the container suite nor the host suite runs for a release yet. |
| Operator machine | Ubuntu 26.04 LTS, runner `ubuntu-latest` | amd64 | verified on a host | The checks and the unit tests run natively, and the essential integration tests deploy from the runner to test servers in containers. |
| Operator machine | Ubuntu 26.04 LTS, runner `ubuntu-26.04-arm` | arm64 | not verified | The checks and the unit tests run natively, and the static commands in containers. No deployment runs on arm64. |
| Operator machine | macOS, runner `macos-latest` | arm64 | verified on a host | The unit tests run natively, and the binary of the release is verified and started as the installation documents it. Deployment, build and delivery through the local registry are verified on Linux only. |
| Operator machine | Debian, `debian:stable` | amd64 | not verified | `version` and `config validate` run in the container, and the `.deb` package is installed, upgraded and removed. The test suite for the operator machine does not run in the container yet. |
| Operator machine | Debian, `debian:stable` | arm64 | not verified | `version` and `config validate` run in the container, and the `.deb` package is installed, upgraded and removed. The test suite for the operator machine does not run in the container yet. |
| Operator machine | Fedora, `fedora:latest` | amd64 | not verified | `version` and `config validate` run in the container, and the `.rpm` package is installed, upgraded and removed. The test suite for the operator machine does not run in the container yet. |
| Operator machine | Fedora, `fedora:latest` | arm64 | not verified | `version` and `config validate` run in the container, and the `.rpm` package is installed, upgraded and removed. The test suite for the operator machine does not run in the container yet. |
| Operator machine | AlmaLinux, `almalinux:latest` | amd64 | not verified | `version` and `config validate` run in the container, and the `.rpm` package is installed, upgraded and removed. The test suite for the operator machine does not run in the container yet. |
| Operator machine | AlmaLinux, `almalinux:latest` | arm64 | not verified | `version` and `config validate` run in the container, and the `.rpm` package is installed, upgraded and removed. The test suite for the operator machine does not run in the container yet. |
| Operator machine | Arch Linux, `archlinux:latest` | amd64 | not verified | `version` and `config validate` run in the container, and the install script installs the binary there. The test suite for the operator machine does not run in the container yet. |

No server platform is verified in a release yet, so no runner image and no kernel is named for one.

The runner `ubuntu-latest` runs Ubuntu 26.04 LTS, and `macos-latest` runs macOS 26; both were read on 31 December 2026 and move with the images of GitHub ([F-1273](design/assumptions.md), [F-762](design/assumptions.md)). The macOS binary is tested on macOS 26 on arm64. Deployment, build and delivery through the local registry are verified on Linux only.

**Tier 2.** Expected to work, not tested for releases:

- Servers: any other Linux server on amd64 or arm64 on which `server check` reports no finding of severity `blocking`, a server with a Tier 1 distribution whose engine does not use the systemd cgroup driver or on which AppArmor is not active included.
- Operator machine: any other Linux distribution with kernel 3.2 or later and the OpenSSH client 8.9 or later, older releases of the distributions of Tier 1, Ubuntu 24.04 LTS, Arch Linux on arm64, distributions derived from Arch Linux, and a Linux distribution in WSL2; macOS on arm64 in a major version newer than that of Tier 1.

**Windows.** No binary for Windows is published. Use the Linux binary in WSL2, as [wsl2.md](wsl2.md) describes.

**Not supported.** Rootless Docker, container engines other than Docker Engine, cgroup version 1, 32-bit systems, servers with an operating system other than Linux, macOS on amd64, and a major version of macOS older than that of Tier 1.

## What is not verified yet

| Verification that the specification promises | Work that adds it |
|---|---|
| The container suite on every Tier 1 distribution of servers, on amd64 and arm64, with the minimum and the newest Docker Engine and the newest image of each line of the ingress, as a job of the release workflow | Plan 0002, work package 3 |
| The host suite on Ubuntu 26.04 LTS on amd64 and arm64 as a job of the release workflow. The workflow `host-suite.yml` runs its first part once a week, outside the release | Plan 0002, work packages 3 and 4 |
| The host suite on Debian 13 in a virtual machine | Plan 0002, work package 5, and open decision D-293 |
| Bash 4.0 with GNU coreutils 8.24 on a server | Plan 0002, work package 2 |
| The test suite for the operator machine natively on arm64 with deployments, in the container userspaces, and with the minimum versions of the OpenSSH client and of Buildx in a container | Plan 0002, work package 4, the operator tests of DST-020 |
