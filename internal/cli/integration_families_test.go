//go:build integration

package cli

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/testserver"
)

// at returns the project with one address of a server in the place of its
// addresses, so that the requests of a load go there.
func (p *webProject) at(address string) *webProject {
	single := *p
	single.addresses = []string{address}
	return &single
}

// TestIntegrationAddressFamilies deploys two projects to a dual-stack
// server, and one of them to a server that is reachable over IPv6 only as
// well. The first project reaches the dual-stack server at its IPv4
// address, and the second at its IPv6 address. On each server a deployment,
// a traffic switch and a rollback succeed while requests over every family
// that the server offers arrive at the ingress, and none of them fails. The
// SSH server of each server states the family of every connection.
//
// This version restores no service with a route ("plan.not_built"). Until it
// does, the rollback is limited to the service without a route, and the
// traffic stays on the version that serves.
//
// Case DST-019-9.
//
// Spec: DST-019, ING-005, REL-038, HST-002
func TestIntegrationAddressFamilies(t *testing.T) {
	image := os.Getenv(envIngressImage)
	if image == "" {
		t.Skipf("%s is not set: the test needs the image of the ingress, which \"make container-suite\" builds", envIngressImage)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Minute)
	defer cancel()
	project := startWebShop(ctx, t, image, testserver.DualStack, testserver.IPv6Only)
	dual, single := project.servers[0], project.servers[1]

	// The addresses at which requests reach the ingress of each server.
	type entrance struct{ name, address string }
	entrances := func(server *testserver.Server, name string) []entrance {
		var found []entrance
		for _, address := range server.NetworkAddresses(ctx, t) {
			family := "IPv6"
			if address.Is4() {
				family = "IPv4"
			}
			found = append(found, entrance{name: name + " over " + family, address: address.String()})
		}
		return found
	}
	both := append(entrances(dual, "web1"), entrances(single, "web2")...)
	if len(both) != 3 {
		t.Fatalf("addresses of the servers: got %v, want IPv4 and IPv6 of web1 and IPv6 of web2", both)
	}

	// worker is a service without a route on the servers that are named.
	worker := func(servers string) string {
		return "  worker:\n    servers: [" + servers + "]\n    stop_timeout: 2s\n    health:\n      stable_period: 1s\n"
	}
	shop := func(t *testing.T) *site {
		t.Helper()
		return project.site(t, webShape{servers: []string{"web1", "web2"}, more: worker("web1, web2")})
	}
	// The second project names the IPv6 address of the same server.
	desk := func(t *testing.T) *site {
		t.Helper()
		server, second := *dual, *project
		server.Address = dual.Address6
		second.servers = []*testserver.Server{&server}
		s := second.secondSite(t, true)
		file, err := os.OpenFile(filepath.Join(s.project, "starshift.yaml"), os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			t.Fatalf("open the configuration of the second project: %v", err)
		}
		_, err = file.WriteString(worker("web1"))
		if err := errors.Join(err, file.Close()); err != nil {
			t.Fatalf("write the configuration of the second project: %v", err)
		}
		s.write(s.project, ".starshift/known_hosts", knownHostsLine("["+dual.Address6+"]:"+strconv.Itoa(dual.Port), hostKeyOf(t, dual), "web1"))
		return s
	}

	run := func(s *site, args ...string) result {
		return s.run(invocation{args: append(args, "--yes"), clock: true, ingressRepository: project.registry.Address + "/starshift-ingress"})
	}
	// count returns the number of connections that a server has accepted
	// over each family.
	count := func(t *testing.T, server *testserver.Server) (four, six int) {
		t.Helper()
		for _, client := range server.Connections(ctx, t) {
			if client.Is4() {
				four++
			} else {
				six++
			}
		}
		return four, six
	}
	// serving is the version that each project serves after its commands.
	serving := map[string]string{}
	client := &http.Client{Timeout: 15 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}

	for _, tc := range []struct {
		name      string
		project   string
		site      func(*testing.T) *site
		servers   []*testserver.Server
		host      string
		entrances []entrance
		// dualFour and dualSix state the families over which the command
		// reaches web1, and reachesSingle whether it reaches web2.
		dualFour, dualSix, reachesSingle bool
	}{
		{name: "shop_on_both_servers", project: "shop", site: shop, servers: project.servers, host: webHost, entrances: both, dualFour: true, reachesSingle: true},
		{name: "desk_on_the_dual_stack_server", project: "desk", site: desk, servers: project.servers[:1], host: plainHost, entrances: both[:2], dualSix: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// A site is the working directory of the process.
			s := tc.site(t)
			// workers returns the images of the service without a route.
			workers := func(t *testing.T) []string {
				t.Helper()
				var images []string
				for _, server := range tc.servers {
					images = append(images, deployedImages(ctx, t, server, "label=dev.starshift.project="+tc.project, "label=dev.starshift.service=worker"))
				}
				return images
			}
			// serves checks that the ingress answers from the version at
			// every address.
			serves := func(t *testing.T, version string) {
				t.Helper()
				for _, e := range tc.entrances {
					status, release, err := project.at(e.address).request(ctx, client, 0, tc.host)
					if err != nil || status != http.StatusOK || release != version {
						t.Errorf("request for %s at %s: got the status %d, the release %q and the error %v, want 200 from %s", tc.host, e.name, status, release, err, version)
					}
				}
			}
			// checked runs a command and checks the family of each of its
			// connections.
			checked := func(t *testing.T, args ...string) result {
				t.Helper()
				dualFour, dualSix := count(t, dual)
				singleFour, singleSix := count(t, single)
				got := run(s, args...)
				four, six := count(t, dual)
				if (four > dualFour) != tc.dualFour || (six > dualSix) != tc.dualSix {
					t.Errorf("%v: got %d connections to web1 over IPv4 and %d over IPv6, want them over IPv4: %t, over IPv6: %t", args, four-dualFour, six-dualSix, tc.dualFour, tc.dualSix)
				}
				four, six = count(t, single)
				if four != singleFour || (six > singleSix) != tc.reachesSingle {
					t.Errorf("%v: got %d connections to web2 over IPv4 and %d over IPv6, want none over IPv4, and over IPv6: %t", args, four-singleFour, six-singleSix, tc.reachesSingle)
				}
				return got
			}
			succeeded := func(t *testing.T, got result, args ...string) {
				t.Helper()
				if got.class != exit.Success {
					t.Fatalf("%v: got the exit class %d, want 0\nstandard output:\n%s\nstandard error:\n%s", args, got.class, got.stdout, got.stderr)
				}
			}
			// underLoad runs a command while requests arrive at every
			// address. None of them fails. With a success the traffic has
			// moved from one version to the other, and without one every
			// answer comes from the first.
			underLoad := func(t *testing.T, from, to string, args ...string) result {
				t.Helper()
				loads := make([]*load, len(tc.entrances))
				for i, e := range tc.entrances {
					loads[i] = project.at(e.address).startLoadFor(ctx, tc.host)
				}
				time.Sleep(time.Second)
				got := checked(t, args...)
				time.Sleep(time.Second)
				for i, l := range loads {
					sent, failures, releases := l.end()
					moved := releases[to] > 0
					if len(failures) != 0 || releases[from] == 0 || moved != (got.class == exit.Success) {
						t.Errorf("requests at %s during %v with the exit class %d: got %d failed of %d and the versions %v, want none failed, answers of %s, and of %s after a success alone: %v",
							tc.entrances[i].name, args, got.class, len(failures), sent, releases, from, to, failures[:min(len(failures), 5)])
					}
					t.Logf("requests at %s during %v: %d sent, %d failed, answered by %v", tc.entrances[i].name, args, sent, len(failures), releases)
				}
				return got
			}

			deploy := []string{"deploy", "--version", "v1"}
			succeeded(t, checked(t, deploy...), deploy...)
			serves(t, "v1")
			before := workers(t)
			deploy = []string{"deploy", "--version", "v2"}
			succeeded(t, underLoad(t, "v1", "v2", deploy...), deploy...)
			serves(t, "v2")
			if after := workers(t); slices.Equal(before, after) || slices.Contains(after, "") {
				t.Fatalf("images of worker after the second version: got %q, want others than %q", after, before)
			}

			back := []string{"rollback"}
			got, left := underLoad(t, "v2", "v1", back...), "v1"
			if got.class == exit.Refused && codeOf(got.err) == string(exit.PlanNotBuilt) {
				t.Logf("a rollback of a service with a route is not built: the rollback is limited to the service without one")
				back, left = append(back, "--services", "worker"), "v2"
				got = checked(t, back...)
			}
			succeeded(t, got, back...)
			serves(t, left)
			if after := workers(t); !slices.Equal(before, after) {
				t.Errorf("images of worker after the rollback: got %q, want those of the first version, %q", after, before)
			}
			serving[tc.project] = left
		})
	}
	// The first project is as its rollback left it.
	for _, e := range both {
		if status, release, err := project.at(e.address).request(ctx, client, 0, webHost); err != nil || status != http.StatusOK || release != serving["shop"] {
			t.Errorf("request for %s at %s after the second project: got the status %d, the release %q and the error %v, want 200 from %s", webHost, e.name, status, release, err, serving["shop"])
		}
	}
}
