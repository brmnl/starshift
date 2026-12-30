//go:build integration

package script

import (
	"context"
	"strings"
	"testing"
	"text/template"
	"time"
)

// A container has no init system, so the Docker service of an installed
// engine does not start in it, and no engine answers. Where a test needs
// an engine that answers, and where it needs an engine with a property
// that the script refuses, a stand-in takes its place: a socket at
// /var/run/docker.sock on which nothing answers, and a program "docker"
// that prints the facts of an engine in the format that the script asks
// for. The stand-in shows what the script does with the answer of an
// engine. It shows nothing about a real engine;
// TestSetupIntegration_RealEngine does.

const (
	// standInDocker is the stand-in for the docker program. It precedes
	// the real program on the search path of the script.
	standInDocker = "/usr/local/bin/docker"
	// The notes of the stand-in for the docker program: its arguments, one
	// per line after their number, and its environment.
	standInArguments   = setupTestDir + "/docker-arguments"
	standInEnvironment = setupTestDir + "/docker-environment"
	standInFacts       = setupTestDir + "/engine-facts"

	// standInID is the identity that the stand-in reports, in the form of
	// an identity of Docker Engine.
	standInID = "5b1f0c9e-7a42-4d8b-9c3e-2f6a1d0e8b47"

	// dockerSocket is the socket of the engine as the script names it,
	// and standInSocket is where it lies.
	dockerSocket  = "/var/run/docker.sock"
	standInSocket = "/run/docker.sock"
)

// standInDockerText is the stand-in for the docker program.
const standInDockerText = `#!/bin/sh
# Stand-in of a test for the docker program: it notes its arguments and
# its environment and prints the facts of an engine.
printf '%s\n' "$#" "$@" >` + standInArguments + `
env >` + standInEnvironment + `
cat ` + standInFacts + `
`

// socketText is a program for perl, which every image holds: it listens
// on the socket "$1" and accepts nothing.
const socketText = `use IO::Socket::UNIX;
unlink $ARGV[0];
my $socket = IO::Socket::UNIX->new(Local => $ARGV[0], Listen => 1) or die "listen: $!";
sleep 86400;
`

// engineFacts is what an engine reports about itself, with the names of
// the fields of the system information of Docker Engine.
type engineFacts struct {
	ID              string
	ServerVersion   string
	Name            string
	KernelVersion   string
	CgroupVersion   string
	Swarm           struct{ LocalNodeState string }
	SecurityOptions []string
}

// render returns the facts in the format that the script asks the docker
// program for, as the docker program renders it.
func (f engineFacts) render(t *testing.T) string {
	t.Helper()
	format, err := template.New("format").Parse(engineInfoFormat)
	if err != nil {
		t.Fatalf("parse the format of the script: got %v, want no error", err)
	}
	var rendered strings.Builder
	if err := format.Execute(&rendered, f); err != nil {
		t.Fatalf("render the format of the script: got %v, want no error", err)
	}
	return rendered.String() + "\n"
}

// soundEngine returns the facts of an engine of the container that the
// script accepts, with the given version.
func (c *setupContainer) soundEngine(ctx context.Context, version string) engineFacts {
	c.t.Helper()
	facts := engineFacts{
		ID:              standInID,
		ServerVersion:   version,
		Name:            strings.TrimSpace(c.run(ctx, "uname", "-n")),
		KernelVersion:   strings.TrimSpace(c.run(ctx, "uname", "-r")),
		CgroupVersion:   "2",
		SecurityOptions: []string{"name=apparmor", "name=seccomp,profile=builtin", "name=cgroupns"},
	}
	facts.Swarm.LocalNodeState = "inactive"
	return facts
}

// standInEngine makes the stand-in for the docker program report the
// facts.
func (c *setupContainer) standInEngine(ctx context.Context, facts engineFacts) {
	c.t.Helper()
	c.write(ctx, standInFacts, "0644", facts.render(c.t))
	c.write(ctx, standInDocker, "0755", standInDockerText)
}

// standInSocketFor starts the stand-in for the socket of the engine and
// gives it to the group, as the Docker service does.
func (c *setupContainer) standInSocketFor(ctx context.Context, group string) {
	c.t.Helper()
	c.exec(ctx, execOptions{detach: true}, "perl", "-e", socketText, standInSocket)
	deadline := time.Now().Add(20 * time.Second)
	for c.exec(ctx, execOptions{}, "test", "-S", dockerSocket).status != 0 {
		if time.Now().After(deadline) {
			c.t.Fatalf("stand-in for the socket of the engine: got none after 20 seconds, want %s", dockerSocket)
		}
		time.Sleep(100 * time.Millisecond)
	}
	c.run(ctx, "chgrp", "--", group, standInSocket)
	c.run(ctx, "chmod", "--", "0660", standInSocket)
}

// A local package source of stand-in packages lets a test decide what a
// transaction of the package manager holds, without the network. The
// packages are empty; their names, versions and relations are what a test
// states.

const (
	// localSource holds the stand-in packages that the package manager
	// can install, and localSpare those that only a test installs.
	localSource = setupTestDir + "/source"
	localSpare  = setupTestDir + "/spare"
)

// standInPackage is an empty package.
type standInPackage struct {
	name, version                 string
	depends, recommends, conflict string
}

// buildPackageText builds an empty package. Arguments: directory, name,
// version, and the fields Depends, Recommends and Conflicts, each empty
// where the package has none.
const buildPackageText = `set -eu
build=$(mktemp -d)
mkdir "$build/DEBIAN"
{
	printf 'Package: %s\nVersion: %s\nArchitecture: all\nMaintainer: test <test@example.invalid>\nDescription: stand-in package of a test\n' "$2" "$3"
	[ -z "$4" ] || printf 'Depends: %s\n' "$4"
	[ -z "$5" ] || printf 'Recommends: %s\n' "$5"
	[ -z "$6" ] || printf 'Conflicts: %s\n' "$6"
} >"$build/DEBIAN/control"
mkdir -p "$1"
dpkg-deb --root-owner-group --build "$build" "$1/$2_$3_all.deb" >/dev/null
rm -rf "$build"
`

// indexSourceText writes the index of the local package source in the
// directory "$1" and makes it the only package source of the container.
const indexSourceText = `set -eu
mkdir -p "$1"
cd "$1"
: >Packages
for file in *.deb; do
	[ -e "$file" ] || continue
	dpkg-deb --field "$file" >>Packages
	printf 'Filename: ./%s\nSize: %s\nSHA256: %s\n\n' "$file" "$(stat -c %s "$file")" "$(sha256sum "$file" | cut -d ' ' -f 1)" >>Packages
done
chmod -R a+rX "$1"
rm -f /etc/apt/sources.list.d/*
: >/etc/apt/sources.list
printf 'deb [trusted=yes] file:%s ./\n' "$1" >/etc/apt/sources.list.d/local.list
rm -rf /var/lib/apt/lists
mkdir -p /var/lib/apt/lists/partial
`

// build builds the stand-in package in a directory of the container.
func (c *setupContainer) build(ctx context.Context, directory string, p standInPackage) {
	c.t.Helper()
	c.sh(ctx, buildPackageText, directory, p.name, p.version, p.depends, p.recommends, p.conflict)
}

// localPackages makes the stand-in packages the only packages that the
// package manager of the container can install.
func (c *setupContainer) localPackages(ctx context.Context, packages ...standInPackage) {
	c.t.Helper()
	c.sh(ctx, `rm -rf -- "$1"`, localSource)
	for _, p := range packages {
		c.build(ctx, localSource, p)
	}
	c.sh(ctx, indexSourceText, localSource)
}

// installSpare builds a stand-in package outside the local package source
// and installs it, as an administrator installs a package by hand.
func (c *setupContainer) installSpare(ctx context.Context, p standInPackage) {
	c.t.Helper()
	c.build(ctx, localSpare, p)
	c.run(ctx, "dpkg", "--install", localSpare+"/"+p.name+"_"+p.version+"_all.deb")
}
