package script

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/script/scripttest"
)

// The routes of a kernel as /proc/net/ipv6_route and /proc/net/route list
// them (F-2953): an IPv6 default route from a router advertisement, one
// that a program set, one that rejects, a route to a link, and the
// default route and a route to a link of IPv4.
const (
	routeAdvertised = "00000000000000000000000000000000 00 00000000000000000000000000000000 00 fe800000000000008cc2dcfffe8b895f 00000400 00000001 00000000 00450003     %s\n"
	routeSet        = "00000000000000000000000000000000 00 00000000000000000000000000000000 00 fe800000000000000000000000000002 00000006 00000001 00000000 00000003     eth0\n"
	routeRejects    = "00000000000000000000000000000000 00 00000000000000000000000000000000 00 00000000000000000000000000000000 ffffffff 00000001 00000000 00200200       lo\n"
	routeLink       = "20010db8000000000000000000000000 40 00000000000000000000000000000000 00 00000000000000000000000000000000 00000100 00000001 00000000 00440001     eth0\n"
	routeFour       = "Iface\tDestination\tGateway \tFlags\tRefCnt\tUse\tMetric\tMask\t\tMTU\tWindow\tIRTT\n"
	routeFourLink   = "eth0\t007100CB\t00000000\t0001\t0\t0\t0\t00FFFFFF\t0\t0\t0\n"
	routeFourReject = "*\t00000000\t00000000\t0201\t0\t0\t0\t00000000\t0\t0\t0\n"
	routeFourWay    = "eth0\t00000000\t017100CB\t0003\t0\t0\t0\t00000000\t0\t0\t0\n"
)

func advertisedOn(device string) string { return strings.Replace(routeAdvertised, "%s", device, 1) }

// The script reads the files of the kernel as they are on a server. Each
// case gives the text of the script a directory of its own in the place
// of /proc.
//
// Spec: NET-036, HST-037
func TestReadRoutes(t *testing.T) {
	scripttest.Require(t)
	local := LocalRunner{Path: toolDir(t, "bash")}
	const four, six = "198.51.100.7 50022 203.0.113.7 22", "2001:db8::1 50022 2001:db8::7 22"
	tests := []struct {
		name       string
		six, four  string
		settings   map[string][2]string
		connection string
		want       Routes
	}{
		{
			name: "from_an_advertisement", six: routeRejects + routeLink + advertisedOn("eth0"), four: routeFour + routeFourWay, connection: four,
			settings: map[string][2]string{"eth0": {"1", "0"}},
			want:     Routes{IPv4: true, Family: FamilyIPv4, Advertised: []AdvertisedRoute{{Interface: "eth0", AcceptRA: "1", Forwarding: "0"}}},
		},
		{
			name: "no_ipv4_default_route", six: advertisedOn("eth0") + advertisedOn("eth0"), four: routeFour + routeFourLink + routeFourReject, connection: six,
			settings: map[string][2]string{"eth0": {"2", "1"}},
			want:     Routes{Family: FamilyIPv6, Advertised: []AdvertisedRoute{{Interface: "eth0", AcceptRA: "2", Forwarding: "1"}}},
		},
		{
			name: "two_interfaces", six: advertisedOn("eth0.100") + advertisedOn("wg$0"),
			settings: map[string][2]string{"eth0.100": {"0", "1"}},
			want:     Routes{Family: FamilyUnknown, Advertised: []AdvertisedRoute{{Interface: "eth0.100", AcceptRA: "0", Forwarding: "1"}, {Interface: "-", AcceptRA: "-", Forwarding: "-"}}},
		},
		{name: "set_by_a_program", six: routeSet + routeRejects, four: routeFour + routeFourWay, connection: four, want: Routes{IPv4: true, Family: FamilyIPv4}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			proc := t.TempDir()
			files := map[string]string{"net/ipv6_route": tt.six, "net/route": tt.four}
			for device, values := range tt.settings {
				files["sys/net/ipv6/conf/"+device+"/accept_ra"] = values[0] + "\n"
				files["sys/net/ipv6/conf/"+device+"/forwarding"] = values[1] + "\n"
			}
			for name, content := range files {
				path := filepath.Join(proc, name)
				if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o750), os.WriteFile(path, []byte(content), 0o600)); err != nil {
					t.Fatal(err)
				}
			}
			runner := elsewhere{Runner: local, proc: proc, connection: tt.connection}
			got, err := ReadRoutes(t.Context(), runner)
			if err != nil || got.IPv4 != tt.want.IPv4 || got.Family != tt.want.Family || !slices.Equal(got.Advertised, tt.want.Advertised) {
				t.Errorf("ReadRoutes: got %+v and %v, want %+v", got, err, tt.want)
			}
		})
	}
	t.Run("no_ipv6", func(t *testing.T) {
		got, err := ReadRoutes(t.Context(), elsewhere{Runner: local, proc: t.TempDir(), connection: four})
		if err != nil || len(got.Advertised) != 0 || got.Family != FamilyIPv4 {
			t.Errorf("ReadRoutes: got %+v and %v, want no route from an advertisement", got, err)
		}
	})
	t.Run("no_list", func(t *testing.T) {
		var failed *FailedError
		proc := t.TempDir()
		if err := os.MkdirAll(filepath.Join(proc, "sys/net/ipv6"), 0o750); err != nil {
			t.Fatal(err)
		}
		_, err := ReadRoutes(t.Context(), elsewhere{Runner: local, proc: proc})
		if !errors.As(err, &failed) || failed.Stage != StageRoutes {
			t.Errorf("ReadRoutes: got %v, want a failure of the stage %s", err, StageRoutes)
		}
	})
	t.Run("this_machine", func(t *testing.T) {
		if _, err := os.Stat("/proc/net/ipv6_route"); err != nil {
			t.Skipf("this machine has no IPv6: %v", err)
		}
		if got, err := ReadRoutes(t.Context(), elsewhere{Runner: local, proc: "/proc", connection: six}); err != nil || got.Family != FamilyIPv6 {
			t.Errorf("ReadRoutes: got %+v and %v, want the routes of this machine and the family of the connection", got, err)
		}
	})
}

// elsewhere runs a script with another directory in the place of /proc
// and, where connection is set, with the variable SSH_CONNECTION of the
// OpenSSH server.
type elsewhere struct {
	Runner
	proc       string
	connection string
}

func (e elsewhere) Run(ctx context.Context, s Script, values []byte) (Output, error) {
	text := strings.ReplaceAll(s.text, "/proc/", e.proc+"/")
	if e.connection != "" {
		text = "SSH_CONNECTION='" + e.connection + "'\n" + text
	}
	return e.Runner.Run(ctx, Script{name: s.name, text: text}, values)
}

// Spec: HST-036
func TestReadRoutes_Answers(t *testing.T) {
	one := []AdvertisedRoute{{Interface: "eth0", AcceptRA: "1", Forwarding: "0"}}
	tests := []struct {
		name   string
		status int
		stdout string
		want   string
		found  Routes
	}{
		{name: "none", stdout: "starshift routes yes ipv4\n", found: Routes{IPv4: true, Family: FamilyIPv4}},
		{name: "one", stdout: "starshift routes no ipv6 eth0 1 0\n", found: Routes{Family: FamilyIPv6, Advertised: one}},
		{name: "a_word_that_is_none", stdout: "starshift routes maybe ipv6\n", want: "failed shell"},
		{name: "a_family_that_is_none", stdout: "starshift routes yes ipx\n", want: "failed shell"},
		{name: "a_value_that_is_none", stdout: "starshift routes yes ipv4 eth0 one 0\n", want: "failed shell"},
		{name: "a_word_too_few", stdout: "starshift routes yes ipv4 eth0 1\n", want: "failed shell"},
		{name: "failed", status: 84, stdout: "starshift failed routes\n", want: "failed routes"},
		{name: "another_status", status: 1, stdout: "starshift routes yes ipv4\n", want: "failed shell"},
		{name: "a_second_line", stdout: "starshift routes yes ipv4\nmore\n", want: "failed shell"},
		{name: "no_output", want: "failed shell"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			found, err := ReadRoutes(t.Context(), answered{out: Output{Status: tt.status, Stdout: []byte(tt.stdout)}})
			if got := describe(err); (err == nil && tt.want != "") || (err != nil && got != tt.want) || found.IPv4 != tt.found.IPv4 || found.Family != tt.found.Family || !slices.Equal(found.Advertised, tt.found.Advertised) {
				t.Errorf("ReadRoutes: got %+v and %q, want %+v and %q", found, got, tt.found, tt.want)
			}
		})
	}
	if _, err := ReadRoutes(t.Context(), probeRunner{err: context.DeadlineExceeded}); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("ReadRoutes of a script that did not end: got %v, want the error of the runner", err)
	}
	if ServerRoutes().Name() != "server-routes" || !slices.Contains(Scripts(), ServerRoutes()) {
		t.Errorf("Scripts: got no script server-routes, want one")
	}
}
