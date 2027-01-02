//go:build integration

package testserver_test

import (
	"context"
	"net/netip"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/testserver"
)

// The variables that select the platforms of TestPlatform, as "make
// container-suite" sets them. Each holds one value or "all". Without them
// the test is skipped: it builds images that the essential set does not
// need.
const (
	distributionVariable = "STARSHIFT_SUITE_DISTRIBUTION"
	engineVariable       = "STARSHIFT_SUITE_ENGINE"
	networkVariable      = "STARSHIFT_SUITE_NETWORK"

	everything = "all"
)

// platformScript reports the distribution of the server and the addresses
// of the connection of the session.
const platformScript = `set -eu
. /etc/os-release
printf 'distribution=%s-%s\n' "$ID" "$VERSION_ID"
read -r client _ server _ <<< "$SSH_CONNECTION"
printf 'client=%s\n' "$client"
printf 'server=%s\n' "$server"
`

// engines returns the versions of Docker Engine under the values of
// engineVariable.
func engines() map[string]string {
	return map[string]string{"minimum": testserver.EngineMinimum, "newest": testserver.EngineNewest}
}

// chosen returns the values that a variable selects out of the known ones.
// A value that is not known ends the test, so that a misspelt selection
// does not pass for a run.
func chosen[T ~string](t *testing.T, variable string, known []T) []T {
	t.Helper()
	value := os.Getenv(variable)
	if value == everything {
		return known
	}
	if !slices.Contains(known, T(value)) {
		t.Fatalf("variable %s: got %q, want %q or one of %q", variable, value, everything, known)
	}
	return []T{T(value)}
}

// TestPlatform starts, for each selected distribution and version of the
// engine, one test server for each selected network, all at the same time
// and with one registry. It checks that every server provides what a server
// has to provide, that its connections have the address family of its
// network, that the servers are independent of each other, and what a stop
// and a start leave of a server. It tests the test server, not starshift,
// and so carries no requirement mark.
func TestPlatform(t *testing.T) {
	if os.Getenv(distributionVariable) == "" && os.Getenv(engineVariable) == "" && os.Getenv(networkVariable) == "" {
		t.Skipf("the variables %s, %s and %s are not set: see \"make container-suite\"", distributionVariable, engineVariable, networkVariable)
	}
	distributions := chosen(t, distributionVariable, testserver.Distributions())
	versions := chosen(t, engineVariable, []string{"minimum", "newest"})
	networks := chosen(t, networkVariable, testserver.Networks())

	started := &names{}
	nothingLeft(t, started)
	for _, distribution := range distributions {
		for _, version := range versions {
			t.Run(string(distribution)+"/"+version, func(t *testing.T) {
				checkPlatforms(t, started, distribution, engines()[version], networks)
			})
		}
	}
}

// checkPlatforms is TestPlatform for one distribution and one version of
// the engine.
func checkPlatforms(t *testing.T, started *names, distribution testserver.Distribution, engine string, networks []testserver.Network) {
	t.Helper()
	ctx := t.Context()
	servers := make([]*testserver.Server, 0, len(networks))
	for _, network := range networks {
		server := testserver.Start(ctx, t, engine, testserver.Userspace(distribution), testserver.Reachable(network),
			testserver.Restartable(), testserver.RootWithoutPassword())
		started.add(server.Name())
		servers = append(servers, server)
	}
	registry := testserver.StartRegistry(ctx, t, servers...)
	started.add(registry.Name())
	image := registry.Address + "/shop/web@" + registry.Publish(ctx, t, "shop/web", "1")

	identities := map[string]bool{}
	for i, server := range servers {
		t.Run(string(networks[i]), func(t *testing.T) {
			client := newClient(t, server)
			checkPlatform(ctx, t, server, client, distribution, networks[i])
			checkEnvironment(ctx, t, client, engine)
			checkRoot(ctx, t, server, client, true)
			checkSessions(ctx, t, client)
			checkContainer(ctx, t, client)
			checkState(ctx, t, server, client)
			checkSetUp(ctx, t, server, client)
			server.Docker(ctx, t, "image", "pull", "--quiet", "--", image)
			checkRestart(ctx, t, server, client, image)
			// The family of the connections is the same after the start.
			checkPlatform(ctx, t, server, client, distribution, networks[i])
			identities[identityOf(ctx, t, server)+" "+server.HostKey] = true
		})
	}
	if !t.Failed() && len(identities) != len(servers) {
		t.Errorf("engines and host keys of %d servers: got %d different ones, want one for each", len(servers), len(identities))
	}
}

// checkPlatform checks that the server holds the distribution, that it has
// addresses of the families of its network and no others, and that a
// session on each address where its SSH server answers runs over the family
// of that address up to the SSH server.
func checkPlatform(ctx context.Context, t *testing.T, server *testserver.Server, c *client, distribution testserver.Distribution, network testserver.Network) {
	t.Helper()
	if server.Distribution != distribution {
		t.Errorf("distribution of the description: got %q, want %q", server.Distribution, distribution)
	}
	endpoints := map[testserver.Network][2]string{
		testserver.IPv4:      {"127.0.0.1", ""},
		testserver.IPv6Only:  {"::1", ""},
		testserver.DualStack: {"127.0.0.1", "::1"},
	}[network]
	if got := [2]string{server.Address, server.Address6}; got != endpoints {
		t.Errorf("addresses of the SSH server: got %q, want %q", got, endpoints)
	}

	addresses := server.NetworkAddresses(ctx, t)
	families := map[bool]int{}
	for _, address := range addresses {
		families[address.Is4()]++
	}
	want := map[testserver.Network]map[bool]int{
		testserver.IPv4:      {true: 1},
		testserver.IPv6Only:  {false: 1},
		testserver.DualStack: {true: 1, false: 1},
	}[network]
	if len(addresses) == 0 || families[true] != want[true] || families[false] != want[false] {
		t.Errorf("addresses on the network %s: got %q, want %d of IPv4 and %d of IPv6", network, addresses, want[true], want[false])
	}

	for _, endpoint := range endpoints {
		if endpoint == "" {
			continue
		}
		reached := *server
		reached.Address = endpoint
		session := &client{server: &reached, knownHosts: c.knownHosts}
		got := parseItems(session.script(ctx, t, platformScript))
		if got["distribution"] != string(distribution) {
			t.Errorf("distribution of the server: got %q, want %q", got["distribution"], distribution)
		}
		for _, side := range []string{"client", "server"} {
			address, err := netip.ParseAddr(got[side])
			if err != nil {
				t.Errorf("address of the %s of a session on %s: %v", side, endpoint, err)
				continue
			}
			if address.Is4() != netip.MustParseAddr(endpoint).Is4() {
				t.Errorf("address of the %s of a session on %s: got %s, want one of the same family", side, endpoint, address)
			}
		}
	}
}

// identityOf returns the identity of the engine of a server.
func identityOf(ctx context.Context, t *testing.T, server *testserver.Server) string {
	t.Helper()
	return strings.TrimSpace(server.Docker(ctx, t, "info", "--format", "{{.ID}}"))
}

// checkRestart stops the server and starts it again, and checks what a
// reboot leaves: the engine with its identity and its containers, of which
// those run that have a restart policy and were not stopped, and the state
// directory. What lay in /run is gone.
func checkRestart(ctx context.Context, t *testing.T, server *testserver.Server, c *client, image string) {
	t.Helper()
	identity := identityOf(ctx, t, server)
	version := server.Exec(ctx, t, "cat", "--", "/var/lib/starshift/VERSION")
	for name, policy := range map[string]string{"always": "always", "stopped": "unless-stopped", "without": "no"} {
		// The program ignores the signal that asks for its end, so the
		// image of the test names one that it cannot ignore.
		server.Docker(ctx, t, "container", "run", "--detach", "--name", name, "--restart", policy, "--stop-signal", "KILL", "--", image, "/usr/bin/sleep", "3600")
	}
	server.Docker(ctx, t, "container", "stop", "--", "stopped")
	server.Exec(ctx, t, "touch", "--", "/run/before", "/var/lib/before")
	running := func() string {
		names := strings.Fields(server.Docker(ctx, t, "container", "ls", "--format", "{{.Names}}"))
		slices.Sort(names)
		return strings.Join(names, " ")
	}
	if got := running(); got != "always without" {
		t.Fatalf("running containers before the restart: got %q, want %q", got, "always without")
	}

	server.Restart(ctx, t)

	if got := running(); got != "always" {
		t.Errorf("running containers after the restart: got %q, want %q", got, "always")
	}
	if got := identityOf(ctx, t, server); got != identity {
		t.Errorf("identity of the engine after the restart: got %q, want %q", got, identity)
	}
	if got := server.Exec(ctx, t, "cat", "--", "/var/lib/starshift/VERSION"); got != version {
		t.Errorf("file VERSION after the restart: got %q, want %q", got, version)
	}
	if got := server.Exec(ctx, t, "find", "/run", "/var/lib", "-maxdepth", "1", "-name", "before"); got != "/var/lib/before\n" {
		t.Errorf("files after the restart: got %q, want the one in /var/lib alone", got)
	}
	// The client knows the port and the host key from before.
	if got := strings.TrimSpace(c.script(ctx, t, "docker container inspect --format '{{.State.Running}}' always\n")); got != "true" {
		t.Errorf("container with a restart policy as the account finds it: got %q, want %q", got, "true")
	}
	// The registry is reached and trusted again.
	server.Docker(ctx, t, "image", "pull", "--quiet", "--", image)
}
