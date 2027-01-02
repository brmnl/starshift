// Package testserver starts the server that integration tests deploy to.
//
// The test server is a container on the Docker Engine of the machine that
// runs the tests. It holds what a server provides: an OpenSSH server that
// accepts one public key for one unprivileged account, Bash, flock, the
// core utilities and a Docker Engine of its own, whose socket the account may
// use. The image is built from the directory "image" by the tests
// themselves, with the engine at the requested version.
//
// Options of Start choose what a server is. Userspace holds the packages,
// the shell and the utilities of another distribution of Tier 1 than Debian
// 13. Reachable gives the server a network with IPv6 alone or with both
// address families. Restartable prepares a server for Restart, which stops
// the server and starts it again, as a reboot does. A test that starts
// several servers gets independent ones: each has an engine, a key, a
// network and a volume of its own.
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
// published on the loopback addresses of the machine only.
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
// test process that is killed, or that go test ends at its time limit,
// removes nothing. For that case every object also carries the label
// "starshift-test.owner", which names a file in the temporary directory
// that the process holds locked until it ends. The next test process
// removes the objects whose file exists and is not locked any more, before
// it creates its first object. Tests of other packages create objects on the
// machine with Create, for the same reason.
//
// An image is known by the label alone, because it can have the names that
// a program under test gives. It stays while a container uses it. An image
// that is built FROM a labelled one inherits the label and is removed with
// it, and a container of such an image inherits it too.
//
// An object whose file does not exist stays, because nothing shows that its
// owner has ended: the temporary directory was cleaned, or the tests ran
// with another one. So do objects without the label: what versions of this
// package without the label left, and what the program under test creates
// itself, such as the container of the local registry, "starshift-transfer-"
// with the identifier of the operation.
// When no integration test runs on the machine, these commands list them,
// and "docker <kind> rm" removes them by name, in this order:
//
//	docker container ls --all --filter name=starshift-test-
//	docker image ls "starshift-test-*"
//	docker image ls "starshift-test-*/*"
//	docker volume ls --filter name=starshift-test-
//	docker network ls --filter name=starshift-test-
//
// The image of the registry is pulled once and stays on the
// machine, as the base image of the test server does.
//
// All files of the package but this one carry the build tag "integration".
package testserver
