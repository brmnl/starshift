// Package testserver starts the server that integration tests deploy to.
//
// The test server is a container on the Docker Engine of the machine that
// runs the tests. It holds what a server provides: an OpenSSH server that
// accepts one public key for one unprivileged account, Bash, flock, GNU
// coreutils and a Docker Engine of its own, whose socket the account may
// use. The image is built from the directory "image" by the tests
// themselves, with the engine at the requested version.
//
// The server holds sudo, and no rule of sudo names the account unless a
// test asks for one with an option of Start: RootWithoutPassword lets the
// account become root without a password, as the account of most servers
// may, and RootWithPassword names it in a rule that asks for a password
// which the account does not have. sudo runs inside the container only,
// started by the program under test over SSH. On a test server of
// StartAdministered the same key may log in as root as well, for the one
// case of "server setup --apply" with an account that is root. The option
// DataDirectory holds the data directory of the engine on a small file
// system in memory, for the tests of the free space of a server.
//
// The container is privileged, because an engine inside a container needs
// that. It shares no namespace and no directory with the machine, has a
// control group namespace and a network of its own, and its SSH port is
// published on the loopback address only.
//
// A test that needs a registry starts one with StartRegistry: the
// official registry image as a container on the networks of its test
// servers, which answers with TLS only. The engines of the servers reach
// it by its name and verify it with a certificate authority that the test
// generates. Its port is published nowhere, and it keeps its images in
// memory. Publish makes an image from programs of a test server and
// pushes it, so that no other registry is contacted.
//
// Every object that a test server or a registry creates carries a name
// that begins with "starshift-test-" and is removed when the test ends. A
// test process that is killed removes nothing; what it leaves is found by
// that prefix. The image of the registry is pulled once and stays on the
// machine, as the base image of the test server does.
//
// All files of the package but this one carry the build tag "integration".
package testserver
