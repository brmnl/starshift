// Package hostsuite is the host suite of docs/spec/17-distribution-and-
// compatibility.md, DST-019: its server is an installation of a Tier 1
// distribution with its own init system and kernel, and not a container.
// The suite installs Docker Engine on that server through "starshift
// server setup --apply", deploys to it, and changes its packages, its
// services and its mounts.
//
// The package holds tests only. The suite itself needs the build tag
// "hostsuite", together with "integration", which the package testserver
// needs; "make host-suite" sets both. Neither "make integration" nor
// "make check" runs it. The tests of its settings run with "make check".
//
// The suite never runs against a machine that is in use. It starts only
// when STARSHIFT_HOST_SUITE_DISPOSABLE says that the server may be
// destroyed, and it changes nothing on a server that
// .github/host-suite/prepare-server.sh has not marked.
//
// The server is reached over SSH alone, for starshift and for the suite
// itself, so the same suite runs against the machine of the tests on its
// loopback address and against a virtual machine. The folder that
// STARSHIFT_HOST_SUITE_DIR names holds what .github/host-suite/build.sh
// made before the Docker Engine of the machine was removed.
package hostsuite
