package main

import (
	"fmt"
	"strings"
)

// verification is the state of verification of a platform of Tier 1 in a
// release (docs/spec/17-distribution-and-compatibility.md, DST-019,
// DST-020).
type verification string

// The three states of verification.
const (
	onHost      verification = "verified on a host"
	inContainer verification = "verified in a container userspace"
	notVerified verification = "not verified"
)

// The machines of a platform.
const (
	server   = "Server"
	operator = "Operator machine"
)

// jobRun is a job of the release workflow, on one runner label, that a
// state of verification rests on. A release is published only after every
// such job has passed. runner is empty for a job that calls another
// workflow and names no runner of its own.
type jobRun struct {
	job    string
	runner string
}

// tierPlatform is a combination of a distribution and an architecture of Tier 1
// with its state of verification in a release made from this source, the
// jobs of the release workflow that establish the state, and a sentence on
// what runs for it and what is not verified.
type tierPlatform struct {
	machine  string
	name     string
	arch     string
	state    verification
	evidence []jobRun
	note     string
}

// tier1 returns every platform of Tier 1 of servers (DST-019) and of the
// operator machine (DST-020), with the state that a release made from this
// source establishes: the state that the jobs of .github/workflows/release.yml
// establish before the release is published, and no other. The compatibility
// matrix in docs/compatibility.md holds the same table, and a test compares
// both with the release workflow (case DST-019-8).
func tier1() []tierPlatform {
	return []tierPlatform{
		{
			machine: server, name: "Debian 13", arch: "amd64", state: notVerified,
			note: "The essential integration tests deploy to test servers with its userspace. Neither the container suite nor the host suite runs for a release yet.",
		},
		{
			machine: server, name: "Debian 13", arch: "arm64", state: notVerified,
			note: "No job of the release runs its userspace on arm64. Neither the container suite nor the host suite runs for a release yet.",
		},
		{
			machine: server, name: "Ubuntu 24.04 LTS", arch: "amd64", state: notVerified,
			note: "The container suite, which alone verifies this release of Ubuntu, does not run for a release yet.",
		},
		{
			machine: server, name: "Ubuntu 24.04 LTS", arch: "arm64", state: notVerified,
			note: "The container suite, which alone verifies this release of Ubuntu, does not run for a release yet.",
		},
		{
			machine: server, name: "Ubuntu 26.04 LTS", arch: "amd64", state: notVerified,
			note: "Neither the container suite nor the host suite runs for a release yet.",
		},
		{
			machine: server, name: "Ubuntu 26.04 LTS", arch: "arm64", state: notVerified,
			note: "Neither the container suite nor the host suite runs for a release yet.",
		},
		{
			machine: operator, name: "Ubuntu 26.04 LTS, runner `ubuntu-latest`", arch: "amd64", state: onHost,
			evidence: []jobRun{{"checks", "ubuntu-latest"}, {"integration", "ubuntu-latest"}, {"security", "ubuntu-latest"}},
			note:     "The checks and the unit tests run natively, and the essential integration tests deploy from the runner to test servers in containers.",
		},
		{
			machine: operator, name: "Ubuntu 26.04 LTS, runner `ubuntu-26.04-arm`", arch: "arm64", state: notVerified,
			note: "The checks and the unit tests run natively, and the static commands in containers. No deployment runs on arm64.",
		},
		{
			machine: operator, name: "macOS, runner `macos-latest`", arch: "arm64", state: onHost,
			evidence: []jobRun{{"checks", "macos-latest"}, {"security", "macos-latest"}, {"artefacts", "macos-latest"}, {"verify", "macos-latest"}},
			note:     "The unit tests run natively, and the binary of the release is verified and started as the installation documents it. Deployment, build and delivery through the local registry are verified on Linux only.",
		},
		{
			machine: operator, name: "Debian, `debian:stable`", arch: "amd64", state: notVerified,
			note: "`version` and `config validate` run in the container, and the `.deb` package is installed, upgraded and removed. The test suite for the operator machine does not run in the container yet.",
		},
		{
			machine: operator, name: "Debian, `debian:stable`", arch: "arm64", state: notVerified,
			note: "`version` and `config validate` run in the container, and the `.deb` package is installed, upgraded and removed. The test suite for the operator machine does not run in the container yet.",
		},
		{
			machine: operator, name: "Fedora, `fedora:latest`", arch: "amd64", state: notVerified,
			note: "`version` and `config validate` run in the container, and the `.rpm` package is installed, upgraded and removed. The test suite for the operator machine does not run in the container yet.",
		},
		{
			machine: operator, name: "Fedora, `fedora:latest`", arch: "arm64", state: notVerified,
			note: "`version` and `config validate` run in the container, and the `.rpm` package is installed, upgraded and removed. The test suite for the operator machine does not run in the container yet.",
		},
		{
			machine: operator, name: "AlmaLinux, `almalinux:latest`", arch: "amd64", state: notVerified,
			note: "`version` and `config validate` run in the container, and the `.rpm` package is installed, upgraded and removed. The test suite for the operator machine does not run in the container yet.",
		},
		{
			machine: operator, name: "AlmaLinux, `almalinux:latest`", arch: "arm64", state: notVerified,
			note: "`version` and `config validate` run in the container, and the `.rpm` package is installed, upgraded and removed. The test suite for the operator machine does not run in the container yet.",
		},
		{
			machine: operator, name: "Arch Linux, `archlinux:latest`", arch: "amd64", state: notVerified,
			note: "`version` and `config validate` run in the container, and the install script installs the binary there. The test suite for the operator machine does not run in the container yet.",
		},
	}
}

// platformTable returns the table of the platforms of Tier 1 with their
// states of verification, in Markdown, as the release notes and the
// compatibility matrix give it (DST-022, DST-040).
func platformTable(platforms []tierPlatform) string {
	var b strings.Builder
	b.WriteString("| Machine | Platform | Architecture | State | What runs before the release is published |\n")
	b.WriteString("|---|---|---|---|---|\n")
	for _, p := range platforms {
		fmt.Fprintf(&b, "| %s | %s | %s | %s | %s |\n", p.machine, p.name, p.arch, p.state, p.note)
	}
	return b.String()
}
