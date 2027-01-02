//go:build integration

package testserver

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/netip"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// Distribution is a distribution of Tier 1 (DST-019), whose packages, shell
// and utilities a test server holds. Its value is the name of the base
// image in the Dockerfile.
type Distribution string

// The distributions of Tier 1.
const (
	Debian13   Distribution = "debian-13"
	Ubuntu2404 Distribution = "ubuntu-24.04"
	Ubuntu2604 Distribution = "ubuntu-26.04"
)

// Distributions returns the distributions of Tier 1.
func Distributions() []Distribution {
	return []Distribution{Debian13, Ubuntu2404, Ubuntu2604}
}

// Network states the address families of the network of a test server, and
// with them the loopback addresses on which its SSH server answers. The
// connection keeps its family up to the SSH server.
type Network string

// The networks of a test server.
const (
	IPv4      Network = "ipv4"
	IPv6Only  Network = "ipv6"
	DualStack Network = "dual-stack"
)

// Networks returns the networks that a test server can have.
func Networks() []Network {
	return []Network{IPv4, IPv6Only, DualStack}
}

// The variables that select the platform of the container suite (DST-019),
// as "make container-suite" sets them. With one of them every test server
// of the process has that platform: the distribution and the network in
// the place of the defaults, where no option of Start names another, and
// the version of the engine in the place of the one that the test names.
// So the integration tests run on every platform of the suite unchanged.
// Without the variables nothing differs.
const (
	DistributionVariable = "STARSHIFT_SUITE_DISTRIBUTION"
	EngineVariable       = "STARSHIFT_SUITE_ENGINE"
	NetworkVariable      = "STARSHIFT_SUITE_NETWORK"
)

// Engines returns the versions of Docker Engine under the values of
// EngineVariable.
func Engines() map[string]string {
	return map[string]string{"minimum": EngineMinimum, "newest": EngineNewest}
}

// selected is the platform that the variables select. The engine is empty
// where the test chooses its version.
type selected struct {
	distribution Distribution
	network      Network
	engine       string
}

// selection reads the variables. A value that names no platform is an
// error, so that a misspelt selection does not pass for a run on another
// platform.
func selection() (selected, error) {
	choice := selected{distribution: Debian13, network: IPv4}
	if value := os.Getenv(DistributionVariable); value != "" {
		choice.distribution = Distribution(value)
		if !slices.Contains(Distributions(), choice.distribution) {
			return selected{}, fmt.Errorf("the variable %s is %q, and the distributions are %q", DistributionVariable, value, Distributions())
		}
	}
	if value := os.Getenv(NetworkVariable); value != "" {
		choice.network = Network(value)
		if !slices.Contains(Networks(), choice.network) {
			return selected{}, fmt.Errorf("the variable %s is %q, and the networks are %q", NetworkVariable, value, Networks())
		}
	}
	if value := os.Getenv(EngineVariable); value != "" {
		version, known := Engines()[value]
		if !known {
			return selected{}, fmt.Errorf("the variable %s is %q, want minimum or newest", EngineVariable, value)
		}
		choice.engine = version
	}
	return choice, nil
}

// createOptions returns the options of "docker network create". The engine
// of the machine chooses the subnet of each family.
func (n Network) createOptions() []string {
	switch n {
	case IPv6Only:
		return []string{"--ipv4=false", "--ipv6"}
	case DualStack:
		return []string{"--ipv6"}
	default:
		return nil
	}
}

// hostAddresses returns the addresses of the machine on which the SSH port
// of the server is published.
func (n Network) hostAddresses() []string {
	switch n {
	case IPv6Only:
		return []string{loopback6}
	case DualStack:
		return []string{loopback, loopback6}
	default:
		return []string{loopback}
	}
}

// Userspace gives the server the packages, the shell and the utilities of
// the distribution in the place of those of Debian 13.
func Userspace(distribution Distribution) Option {
	return func(s *settings) { s.distribution = distribution }
}

// Reachable gives the server a network with the address families that the
// value states, in the place of IPv4 alone.
func Reachable(network Network) Option {
	return func(s *settings) { s.network = network }
}

const (
	// runtimeFiles is the file system in memory of a restartable server at
	// /run. It is empty after a stop and a start, as after a reboot.
	runtimeFiles = "/run:rw,exec,nosuid,nodev,mode=755"

	// stopSeconds is the time that the services of a server get for their
	// end. The engine of the server stops its containers in it, each with
	// a stop timeout of 10 seconds unless the container names another.
	stopSeconds = "60"

	// The ports of a restartable and of a dual-stack server. They lie below
	// 32768, where the ports begin that Linux gives to a program which
	// names none, so that no other program gets the port of a server while
	// the server is stopped.
	firstPort = 20000
	portCount = 10000
)

// Restartable prepares a server for Restart: its SSH server answers on the
// same port after every start, and /run is a file system in memory.
func Restartable() Option {
	return func(s *settings) { s.restartable = true }
}

// Restart stops the test server and starts it again, in the place of a
// reboot, and waits until its engine and its SSH server answer. The server
// was started with Restartable. Every process of the server ends: the
// services get a signal first, and the engine stops its containers. What
// lies on a disk stays: the data directory of the engine, the state
// directory, the host key and the accounts. What lies in /run is gone.
//
// A reboot does more. The kernel, its clocks and its boot identifier are
// those of the machine and go on, and no init system starts the services.
func (s *Server) Restart(ctx context.Context, t *testing.T) {
	t.Helper()
	if !s.fixedPort {
		t.Fatalf("testserver: the test server was started without the option Restartable")
	}
	if _, err := docker(ctx, programTimeout, "container", "stop", "-t", stopSeconds, "--", s.name); err != nil {
		t.Fatalf("testserver: stop the container: %v", err)
	}
	if _, err := docker(ctx, commandTimeout, "container", "start", "--", s.name); err != nil {
		t.Fatalf("testserver: start the container again: %v", err)
	}
	network := IPv4
	switch {
	case s.Address6 != "":
		network = DualStack
	case s.Address == loopback6:
		network = IPv6Only
	}
	again, err := awaitServer(ctx, s.name, network)
	if err != nil {
		t.Fatalf("testserver: %v\nlog of the container:\n%s", err, containerLog(ctx, s.name))
	}
	if again.Port != s.Port || again.HostKey != s.HostKey || again.EngineVersion != s.EngineVersion {
		t.Fatalf("testserver: after the restart: got the port %d, the host key %q and Docker Engine %s, want %d, %q and %s as before",
			again.Port, again.HostKey, again.EngineVersion, s.Port, s.HostKey, s.EngineVersion)
	}
}

// Connections returns the address of the client of each connection that the
// SSH server of the test server has accepted since its start, as the server
// saw it, in their order.
func (s *Server) Connections(ctx context.Context, t *testing.T) []netip.Addr {
	t.Helper()
	// The server writes its log to standard error.
	_, log, err := run(ctx, commandTimeout, "docker", "container", "logs", "--", s.name)
	if err != nil {
		t.Fatalf("testserver: read the log of the test server: %v", err)
	}
	var clients []netip.Addr
	for line := range strings.Lines(log) {
		rest, found := strings.CutPrefix(line, "Connection from ")
		if !found {
			continue
		}
		text, _, _ := strings.Cut(rest, " ")
		client, err := netip.ParseAddr(text)
		if err != nil {
			t.Fatalf("testserver: address of a connection: %v", err)
		}
		clients = append(clients, client)
	}
	return clients
}

// publishedPort returns the port of the machine on which the container is
// published, from the lines of "docker container port". It is the same on
// each of the addresses, and no other address is published.
func publishedPort(published string, addresses []string) (int, error) {
	var found []string
	port := ""
	for line := range strings.Lines(published) {
		address, text, err := net.SplitHostPort(strings.TrimSpace(line))
		if err != nil {
			return 0, err
		}
		if port != "" && text != port {
			return 0, fmt.Errorf("got %q, want the same port on every address", published)
		}
		port = text
		found = append(found, address)
	}
	slices.Sort(found)
	if !slices.Equal(found, addresses) {
		return 0, fmt.Errorf("got %q, want the addresses %q", published, addresses)
	}
	return strconv.Atoi(port)
}

// portOnAll returns a port on which nothing of the machine listens on any of
// the addresses.
func portOnAll(ctx context.Context, addresses []string) (int, error) {
	for range 50 {
		offset, err := rand.Int(rand.Reader, big.NewInt(portCount))
		if err != nil {
			return 0, fmt.Errorf("random port: %w", err)
		}
		port := firstPort + int(offset.Int64())
		if !slices.ContainsFunc(addresses, func(address string) bool { return !isFree(ctx, address, port) }) {
			return port, nil
		}
	}
	return 0, errors.New("no free port was found for the test server")
}

// isFree reports whether a program can listen on the port of the address.
func isFree(ctx context.Context, address string, port int) bool {
	var configuration net.ListenConfig
	listener, err := configuration.Listen(ctx, "tcp", net.JoinHostPort(address, strconv.Itoa(port)))
	return err == nil && listener.Close() == nil
}
