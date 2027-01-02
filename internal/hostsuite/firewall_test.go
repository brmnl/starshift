//go:build hostsuite

package hostsuite

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"testing"
)

// The server has an active firewall front end, as a server on the internet
// has: UFW with its default policy, which denies incoming connections and
// permits outgoing ones and those of the loopback interface. The suite
// sets it up in the place of whoever operates the server; starshift is to
// change none of it. No rule permits a port: the runner keeps its own
// connections, which it opens itself, and the suite reaches the SSH
// service on a loopback address. A server that the suite reaches from
// another machine needs a rule for the SSH port before this runs.
const enableFrontEnd = `set -eu
ufw --force reset >/dev/null
ufw default deny incoming
ufw default allow outgoing
ufw --force enable
ufw status verbose
`

// confineUplink drops every new connection that reaches a container
// through the interface of the default route. The ingress of the suite
// publishes its ports on every address, which the front end does not
// filter, and a hosted runner offers no service to others. The rule is in
// the chain that Docker Engine keeps for whoever operates the server.
const confineUplink = `set -eu
uplink=$(ip -o -4 route show default | awk '{ for (i = 1; i < NF; i++) if ($i == "dev") { print $(i + 1); exit } }')
[[ -n $uplink ]]
for program in iptables ip6tables; do
  "$program" --check DOCKER-USER --in-interface "$uplink" --match conntrack --ctstate NEW --jump DROP 2>/dev/null ||
    [[ $1 == check ]] ||
    "$program" --insert DOCKER-USER --in-interface "$uplink" --match conntrack --ctstate NEW --jump DROP
  "$program" --check DOCKER-USER --in-interface "$uplink" --match conntrack --ctstate NEW --jump DROP
done
echo "$uplink"
`

// readRules prints every chain and rule with its program and its table,
// without the counters.
const readRules = `set -euo pipefail
for program in iptables-save ip6tables-save; do
  "$program" | sed -e 's/ \[[0-9]*:[0-9]*\]$//' | awk -v program="$program" '/^\*/ { table = $0; next } /^#/ || /^COMMIT/ { next } { print program, table, $0 }'
done
`

// readFrontEnd prints the digests of the files of the front end and of
// the configuration of Docker Engine.
const readFrontEnd = `set -euo pipefail
find /etc/ufw /etc/default/ufw -type f -exec sha256sum {} + | sort -k 2
if [[ -e /etc/docker/daemon.json ]]; then sha256sum /etc/docker/daemon.json; else echo 'no /etc/docker/daemon.json'; fi
`

// firewall is what a server holds of its firewall.
type firewall struct {
	rules []string
	files string
}

// firewall reads the rules and the files of the front end.
func (s *server) firewall(ctx context.Context, t *testing.T) firewall {
	t.Helper()
	f := firewall{rules: strings.Split(s.script(ctx, t, readRules), "\n"), files: s.script(ctx, t, readFrontEnd)}
	if !slices.ContainsFunc(f.rules, func(rule string) bool { return strings.Contains(rule, "ufw-before-input") }) {
		t.Fatalf("rules of the server: got none of UFW, want the front end active\n%s", strings.Join(f.rules, "\n"))
	}
	return f
}

// wantKept checks that the rules from before are in place in their order,
// that the engine alone added others, and that no file has changed.
func (s *server) wantKept(ctx context.Context, t *testing.T, before firewall) {
	t.Helper()
	after := s.firewall(ctx, t)
	lost, foreign := compareRules(before.rules, after.rules)
	if len(lost) > 0 || len(foreign) > 0 {
		t.Errorf("rules of the server: got these lost or moved\n%s\nand these new ones that are not of the engine\n%s\nwant neither", strings.Join(lost, "\n"), strings.Join(foreign, "\n"))
	}
	if len(after.rules) == len(before.rules) {
		t.Errorf("rules of the server: got no new one, want those of the engine, so that the comparison shows something")
	}
	if after.files != before.files {
		t.Errorf("files of the front end and of the engine: got\n%s\nwant them unchanged\n%s", after.files, before.files)
	}
}

// The names and addresses of a machine outside the server: a network
// namespace that a pair of interfaces connects to the server, with
// addresses that are kept for documentation.
const (
	outside   = "host-suite-client"
	link      = "host-suite0"
	serverIP4 = "192.0.2.1"
	serverIP6 = "2001:db8::1"
	// plainPort is the port of a program of the server that runs in no
	// container.
	plainPort = "18081"
)

const addOutside = `set -eu
ip netns add "$1"
ip link add "$2" type veth peer name eth0 netns "$1"
ip address add "$3/24" dev "$2"
ip address add "$4/64" dev "$2" nodad
ip link set "$2" up
ip -n "$1" address add 192.0.2.2/24 dev eth0
ip -n "$1" address add 2001:db8::2/64 dev eth0 nodad
ip -n "$1" link set eth0 up
install -d -m 0755 /run/host-suite-empty
for address in "$3" "$4"; do
  systemd-run --quiet --collect --unit "host-suite-plain-${address//[.:]/-}" python3 -m http.server --bind "$address" --directory /run/host-suite-empty "$5"
done
`

const removeOutside = `systemctl stop 'host-suite-plain-*.service'
for program in iptables ip6tables; do
  while "$program" --delete DOCKER-USER --in-interface "$2" --protocol tcp --match conntrack --ctorigdstport "$3" --jump DROP 2>/dev/null; do :; done
done
ip link delete "$2"
ip netns delete "$1"
`

// denyOutside is the rule of whoever operates the server that keeps the
// machine outside from the port of the ingress.
const denyOutside = `set -eu
for program in iptables ip6tables; do
  "$program" --insert DOCKER-USER --in-interface "$1" --protocol tcp --match conntrack --ctorigdstport "$2" --jump DROP
done
`

// askFrom requests a URL with the host name of the route, in the network
// namespace $1 or, when it is empty, on the server itself, and prints the
// status and the version that the application named. The status is 000
// where no connection was made.
const askFrom = `inside=()
[[ -z $1 ]] || inside=(ip netns exec "$1")
"${inside[@]}" curl --silent --globoff --noproxy '*' --max-time "$4" --retry "$5" --retry-connrefused --output /dev/null --write-out "%{http_code} %header{$3}" --header "Host: $2" -- "$6" || :
`

// from sends one request as askFrom does and returns what it prints.
func (s *server) from(ctx context.Context, t *testing.T, namespace, address, port string) string {
	t.Helper()
	if strings.Contains(address, ":") {
		address = "[" + address + "]"
	}
	limit, retries := "3", "0"
	if namespace == "" {
		// A program that was started a moment ago may not listen yet.
		limit, retries = "15", "5"
	}
	return s.script(ctx, t, askFrom, namespace, webHost, releaseHeader, limit, retries, "http://"+address+":"+port+"/")
}

// publicIngress checks an ingress that publishes its ports on every
// address of a server whose front end denies incoming connections, as a
// machine outside the server sees it, over IPv4 and IPv6.
//
// The front end applies to a program of the server and not to a published
// port, and a rule in the chain DOCKER-USER does: this is what the finding
// net.firewall_frontend is to state (NET-034). This version does not
// report that finding.
func publicIngress(ctx context.Context, t *testing.T, s *server) {
	t.Helper()
	// The form of case ING-005-1, with other ports than 80 and 443.
	want := []string{
		"443/tcp -> 0.0.0.0:" + httpsPort, "443/tcp -> [::]:" + httpsPort, "443/udp -> 0.0.0.0:" + httpsPort, "443/udp -> [::]:" + httpsPort,
		"80/tcp -> 0.0.0.0:" + httpPort, "80/tcp -> [::]:" + httpPort,
	}
	got := strings.Split(s.root(ctx, t, "docker", "container", "port", "starshift-ingress"), "\n")
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Errorf("bindings of the ingress: got %q, want %q", got, want)
	}

	t.Cleanup(func() { //nolint:contextcheck // The network is removed when the test has ended, with a time limit of its own.
		if stdout, stderr, err := s.try(context.Background(), commandTimeout, "bash", "-c", removeOutside, "bash", outside, link, httpPort); err != nil {
			t.Errorf("remove the machine outside the server: %v\n%s%s", err, stdout, stderr)
		}
	})
	s.script(ctx, t, addOutside, outside, link, serverIP4, serverIP6, plainPort)
	for _, address := range []string{serverIP4, serverIP6} {
		if got := s.from(ctx, t, "", address, plainPort); !strings.HasPrefix(got, "200") {
			t.Errorf("program of the server at %s, asked on the server: got %q, want the status 200", address, got)
		}
		if got := s.from(ctx, t, outside, address, plainPort); !strings.HasPrefix(got, "000") {
			t.Errorf("program of the server at %s, asked from outside: got %q, want no connection, because the front end denies it", address, got)
		}
		if got := s.from(ctx, t, outside, address, httpPort); got != "200 v2" {
			t.Errorf("ingress at %s, asked from outside: got %q, want the status 200 from the version v2", address, got)
		}
	}
	s.script(ctx, t, denyOutside, link, httpPort)
	for _, address := range []string{serverIP4, serverIP6} {
		if got := s.from(ctx, t, outside, address, httpPort); !strings.HasPrefix(got, "000") {
			t.Errorf("ingress at %s, asked from outside with a rule in DOCKER-USER: got %q, want no connection", address, got)
		}
	}
	if status, release, err := s.request(ctx); err != nil || status != http.StatusOK || release != "v2" {
		t.Errorf("request on the server with a rule in DOCKER-USER: got the status %d, the release %q and error %v, want 200 from the version v2", status, release, err)
	}
}

// setBackend writes the configuration of Docker Engine, or removes it when
// it is empty, restarts the engine and prints what the engine reports
// about its firewall.
const setBackend = `set -eu
if [[ -n $1 ]]; then
  install -d -m 0755 /etc/docker
  printf '%s\n' "$1" > /etc/docker/daemon.json
else
  rm -f /etc/docker/daemon.json
fi
systemctl reset-failed docker.service
systemctl restart docker.service
timeout 60 docker info --format '{{json .FirewallBackend}}'
`

// otherBackend deploys to an engine with the firewall backend nftables,
// which starshift accepts with a warning (case NET-032-1), and returns the
// server to the backend iptables.
func otherBackend(ctx context.Context, t *testing.T, s *server, shop *project) {
	t.Helper()
	t.Cleanup(func() { //nolint:contextcheck // The engine gets its settings back when the test has ended, with a time limit of its own.
		if stdout, stderr, err := s.try(context.Background(), commandTimeout, "bash", "-c", setBackend, "bash", ""); err != nil || !strings.Contains(stdout, `"iptables"`) {
			t.Errorf("return to the backend iptables: got %q and error %v\n%s", stdout, err, stderr)
		}
		// The engine removes its chains when it changes the backend.
		if stdout, stderr, err := s.try(context.Background(), commandTimeout, "bash", "-c", confineUplink, "bash", "add"); err != nil {
			t.Errorf("close the interface of the default route: %v\n%s%s", err, stdout, stderr)
		}
	})
	if got := s.script(ctx, t, setBackend, `{"firewall-backend": "nftables"}`); !strings.Contains(got, `"nftables"`) {
		t.Fatalf("firewall backend of the engine: got %s, want nftables", got)
	}
	s.publishApplication(ctx, t)
	// The version v2 runs before and after.
	for _, version := range []string{"v1", "v2"} {
		// The warning is in the progress on standard error and in the
		// result on standard output, once in each.
		stdout, stderr := shop.starshift(ctx, t, 0, "deploy", "--version", version, "--yes")
		for name, text := range map[string]string{"standard output": stdout, "standard error": stderr} {
			if got := strings.Count(text, "(net.firewall_backend_experimental)"); got != 1 {
				t.Errorf("warnings net.firewall_backend_experimental on %s: got %d, want 1", name, got)
			}
		}
		if status, release, err := s.request(ctx); err != nil || status != http.StatusOK || release != version {
			t.Errorf("request on the server: got the status %d, the release %q and error %v, want 200 from the version %s", status, release, err, version)
		}
	}
}
