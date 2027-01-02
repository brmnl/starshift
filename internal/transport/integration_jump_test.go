//go:build integration

package transport

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/testserver"
)

// jumpRoute is a server behind two jump servers. The first jump server is the
// SSH server of the test server, and the others are further SSH servers
// inside it, each with its own host key.
type jumpRoute struct {
	server Server
	// keys holds the host key of each hop in route order.
	keys []string
	// second and last are the SSH servers of the second jump server and of
	// the server.
	second, last *testserver.SSHService
}

// startRoute starts the SSH servers of a route. The ports are those of the
// second jump server and of the server.
func (w *world) startRoute(ctx context.Context, t *testing.T, ports [2]int, linesOfSecond ...string) jumpRoute {
	t.Helper()
	second := w.server.StartSSHService(ctx, t, "127.0.0.2", ports[0], linesOfSecond...)
	last := w.server.StartSSHService(ctx, t, "127.0.0.3", ports[1])
	return jumpRoute{
		server: Server{Name: "web1", Host: last.Address, User: w.server.Account, Port: last.Port, Jump: []Hop{
			{Host: w.server.Address, User: w.server.Account, Port: w.server.Port},
			{Host: second.Address, User: w.server.Account, Port: second.Port},
		}},
		keys:   []string{w.server.HostKey, second.HostKey, last.HostKey},
		second: second,
		last:   last,
	}
}

// trusted returns the lines of the project file for the hops of a route:
// the first under its address, the others under their route identifier.
func (r jumpRoute) trusted() []string {
	lines := make([]string, 0, len(r.keys))
	for i, h := range r.server.hops() {
		name := h.identifier()
		if name == "" {
			name = "[" + h.settings().Host + "]:" + strconv.Itoa(h.settings().Port)
		}
		lines = append(lines, name+" "+r.keys[i]+"\n")
	}
	return lines
}

// startAgent starts an SSH agent that holds no identity and refuses every
// request. It returns its socket and the number of requests.
func startAgent(t *testing.T) (string, *atomic.Int32) {
	t.Helper()
	// The path of a socket is limited to about 100 characters, which the
	// temporary directory of a test can exceed.
	directory, err := os.MkdirTemp("", "agent")
	if err != nil {
		t.Fatalf("folder of the agent: %v", err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(directory); err != nil {
			t.Errorf("remove the folder of the agent: %v", err)
		}
	})
	socket := filepath.Join(directory, "socket")
	listener, err := (&net.ListenConfig{}).Listen(context.Background(), "unix", socket)
	if err != nil {
		t.Fatalf("start the agent: %v", err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	asked := &atomic.Int32{}
	go func() {
		for {
			client, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				defer func() { _ = client.Close() }()
				for {
					// A message is its length in four bytes and its content.
					// The answer is the one byte SSH_AGENT_FAILURE.
					var length uint32
					if binary.Read(client, binary.BigEndian, &length) != nil {
						return
					}
					if _, err := io.CopyN(io.Discard, client, int64(length)); err != nil {
						return
					}
					asked.Add(1)
					if _, err := client.Write([]byte{0, 0, 0, 1, 5}); err != nil {
						return
					}
				}
			}()
		}
	}()
	return socket, asked
}

// jumpSite creates a site for a route with the given project file.
func (w *world) jumpSite(t *testing.T, settings Settings, server Server, lines []string) *site {
	t.Helper()
	content := strings.Join(lines, "")
	return w.build(t, surroundings{settings: settings, servers: []Server{server}, knownHosts: &content})
}

// Spec: HST-011, HST-012, HST-015, HST-016, HST-017, HST-024
func (w *world) testJumpServers(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := w.startRoute(ctx, t, [2]int{2301, 2302})
	// The client has an agent and may use it. It reaches the server with
	// it, and no variable names an agent there: nothing was forwarded.
	socket, asked := startAgent(t)
	known := strings.Join(r.trusted(), "")
	s := w.build(t, surroundings{servers: []Server{r.server}, knownHosts: &known, agent: socket})
	connection, err := s.dialer.Connect(ctx, Target{Server: "web1", Agent: true})
	if err != nil {
		t.Fatalf("Connect: got the error %v, want none", err)
	}
	s.note(connection)
	if asked.Load() == 0 {
		t.Error("agent of the operator: got no request, want the client to have asked it, or the test shows nothing about forwarding")
	}

	stdout, _, err := output(ctx, t, connection, `echo "$SSH_CONNECTION"; echo "agent=${SSH_AUTH_SOCK:-none}"`, nil)
	if err != nil {
		t.Fatalf("command on the server: got the error %v, want none", err)
	}
	if want := " 127.0.0.3 2302\nagent=none\n"; !strings.HasSuffix(stdout, want) {
		t.Errorf("connection that the server sees: got %q, want it to end with %q", stdout, want)
	}
	// The jump server relays the connection and runs nothing.
	if log := r.second.Log(ctx, t); !strings.Contains(log, "Accepted publickey") || strings.Contains(log, "Starting session") {
		t.Errorf("log of the jump server: got\n%s\nwant an accepted key and no session", log)
	}
	if log := r.last.Log(ctx, t); !strings.Contains(log, "Starting session") {
		t.Errorf("log of the server: got\n%s\nwant the session of the command", log)
	}
	// The client states the account and the accepted key of each jump
	// server.
	passed := connection.Jumps()
	if len(passed) != 2 {
		t.Fatalf("jump servers: got %+v, want 2", passed)
	}
	for i, hop := range passed {
		key, err := ParseHostKey(strings.Fields(r.keys[i])[0], strings.Fields(r.keys[i])[1])
		if err != nil {
			t.Fatalf("host key of the hop %d: %v", i+1, err)
		}
		if hop.Account != w.server.Account || hop.Port != r.server.Jump[i].Port || hop.Key.Fingerprint != key.Fingerprint() || hop.Key.Source != sourceProject || hop.Key.Line != i+1 {
			t.Errorf("jump server %d: got %+v, want the account %s, the port %d and the key %s of the line %d", i+1, hop, w.server.Account, r.server.Jump[i].Port, key.Fingerprint(), i+1)
		}
	}
	// The client moves to the background by a further process, so those of
	// the jump servers are not below the master. They are found by their
	// working directory, which is the runtime directory.
	jumps := slices.DeleteFunc(processesIn(s.dialer.runtime.Path()), func(pid int) bool { return pid == connection.pid })
	if len(jumps) < 2 {
		t.Errorf("processes of the jump servers beside the master: got %v, want at least 2", jumps)
	}
	if err := connection.Close(ctx); err != nil {
		t.Errorf("Close: got the error %v, want none", err)
	}
	if !endsSoon(s) {
		t.Error("processes of the jump servers: got one that still runs after Close, want none")
	}
}

// Spec: HST-015, HST-023, HST-024, HST-025, HST-026, HST-052
func (w *world) testJumpServerHostKeys(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := w.startRoute(ctx, t, [2]int{2303, 2304})
	all := r.trusted()
	generated := newHostKey(t)
	other := generated.Type() + " " + generated.Encoded()
	name := func(line string) string { return strings.Fields(line)[0] }
	plain := func(i int) string {
		h := r.server.hops()[i].settings()
		return fmt.Sprintf("[%s]:%d %s\n", h.Host, h.Port, r.keys[i])
	}
	tests := []struct {
		name    string
		lines   []string
		want    exit.Code
		wantHop string
	}{
		{name: "first_unknown", lines: all[1:], want: exit.SSHHostKeyUnknown, wantHop: "hop 1 of 3"},
		{name: "second_unknown", lines: []string{all[0], all[2]}, want: exit.SSHHostKeyUnknown, wantHop: "hop 2 of 3"},
		{name: "second_known_under_its_address_only", lines: []string{all[0], plain(1), all[2]}, want: exit.SSHHostKeyUnknown, wantHop: "hop 2 of 3"},
		{name: "second_changed", lines: []string{all[0], name(all[1]) + " " + other + "\n", all[2]}, want: exit.SSHHostKeyChanged, wantHop: "hop 2 of 3"},
		{name: "first_changed", lines: []string{name(all[0]) + " " + other + "\n", all[1], all[2]}, want: exit.SSHHostKeyChanged, wantHop: "hop 1 of 3"},
		{name: "first_revoked", lines: append([]string{"@revoked " + all[0]}, all...), want: exit.SSHHostKeyRevoked, wantHop: "hop 1 of 3"},
		{name: "second_revoked", lines: append([]string{"@revoked " + all[1]}, all...), want: exit.SSHHostKeyRevoked, wantHop: "hop 2 of 3"},
		{name: "server_revoked", lines: append([]string{"@revoked " + all[2]}, all...), want: exit.SSHHostKeyRevoked, wantHop: "hop 3 of 3"},
		{name: "server_unknown", lines: all[:2], want: exit.SSHHostKeyUnknown, wantHop: "hop 3 of 3"},
		{name: "server_changed", lines: []string{all[0], all[1], name(all[2]) + " " + other + "\n"}, want: exit.SSHHostKeyChanged, wantHop: "hop 3 of 3"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			s := w.jumpSite(t, Settings{}, r.server, test.lines) //nolint:contextcheck // The site is closed with the test, without a context.
			_, e := s.refused(ctx, test.want)
			if !strings.Contains(e.Cause, test.wantHop) {
				t.Errorf("cause: got %q, want %q", e.Cause, test.wantHop)
			}
		})
	}
	// No failure above authenticated to the server.
	if log := r.last.Log(ctx, t); strings.Contains(log, "Accepted publickey") {
		t.Errorf("log of the server: got\n%s\nwant no authentication", log)
	}
}

// The host keys of a hop are read only through hops that are trusted, and
// the client authenticates on those alone.
//
// Spec: HST-015, HST-024, HST-029
func (w *world) testJumpServerHopKeys(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := w.startRoute(ctx, t, [2]int{2316, 2317})
	lines := r.trusted()
	for index := range r.server.hops() {
		t.Run(fmt.Sprintf("hop_%d", index+1), func(t *testing.T) {
			s := w.jumpSite(t, Settings{}, r.server, lines[:index]) //nolint:contextcheck // The site is closed with the test, without a context.
			offer, err := s.dialer.FetchHopKeys(ctx, Target{Server: "web1"}, index)
			if err != nil {
				t.Fatalf("FetchHopKeys: got the error %v, want none", err)
			}
			var offered []string
			for _, key := range offer.Keys {
				offered = append(offered, offer.Name+" "+key.Type()+" "+key.Encoded()+"\n")
			}
			if offer.Hop != index || !slices.Contains(offered, lines[index]) {
				t.Errorf("FetchHopKeys: got the hop %d and the keys %q, want the hop %d and %q", offer.Hop, offered, index, lines[index])
			}
			recorded, err := s.dialer.RecordedKeys(ctx, offer)
			if err != nil || len(recorded) != 0 {
				t.Errorf("RecordedKeys: got %+v and the error %v, want none", recorded, err)
			}
			if index == 0 {
				return
			}
			// Without the key of the hop before it, the hop is not reached.
			missing := w.jumpSite(t, Settings{}, r.server, lines[:index-1]) //nolint:contextcheck // The site is closed with the test, without a context.
			_, err = missing.dialer.FetchHopKeys(ctx, Target{Server: "web1"}, index)
			if e := structured(t, err); e.Code != exit.SSHHostKeyUnknown || !strings.Contains(e.Cause, fmt.Sprintf("hop %d of 3", index)) {
				t.Errorf("FetchHopKeys without a trusted hop %d: got the code %s and the cause %q, want %s at that hop", index, e.Code, e.Cause, exit.SSHHostKeyUnknown)
			}
			if !endsSoon(s) || !endsSoon(missing) {
				t.Error("processes of the jump servers: got one that still runs after the fetch, want none")
			}
		})
	}
	// The second jump server was passed for the key of the server. The
	// server itself was asked for no authentication.
	if log := r.second.Log(ctx, t); !strings.Contains(log, "Accepted publickey") || strings.Contains(log, "Starting session") {
		t.Errorf("log of the second jump server: got\n%s\nwant an accepted key and no session", log)
	}
	if log := r.last.Log(ctx, t); strings.Contains(log, "Accepted") || strings.Contains(log, "userauth-request") {
		t.Errorf("log of the server: got\n%s\nwant no authentication", log)
	}
}

// Spec: HST-015, HST-038, HST-040, HST-052
func (w *world) testJumpServerFailures(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	refusing := w.startRoute(ctx, t, [2]int{2305, 2306}, "AllowTcpForwarding no")
	denying := w.startRoute(ctx, t, [2]int{2307, 2308}, "AuthorizedKeysFile none")
	frozen := w.startRoute(ctx, t, [2]int{2309, 2310})
	frozen.second.Freeze(ctx, t)
	closed := w.startRoute(ctx, t, [2]int{2311, 2312})
	closed.server.Port = 2399
	unresolved := closed
	unresolved.server.Host = "no-such-name.invalid"

	tests := []struct {
		name         string
		route        jumpRoute
		want         exit.Code
		wantHop      string
		wantAttempts int
	}{
		{name: "relaying_refused", route: refusing, want: exit.SSHForwardingDenied, wantHop: "hop 2 of 3", wantAttempts: 1},
		{name: "key_refused", route: denying, want: exit.SSHAuthentication, wantHop: "hop 2 of 3", wantAttempts: 1},
		{name: "no_answer", route: frozen, want: exit.SSHTimeout, wantHop: "hop 2 of 3", wantAttempts: 4},
		{name: "closed_port_of_the_server", route: closed, want: exit.SSHRefused, wantHop: "hop 3 of 3", wantAttempts: 4},
		{name: "unknown_name_of_the_server", route: unresolved, want: exit.SSHNameUnresolved, wantHop: "hop 3 of 3", wantAttempts: 1},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			s := w.jumpSite(t, Settings{ConnectTimeout: 2 * time.Second}, test.route.server, test.route.trusted()) //nolint:contextcheck // The site is closed with the test, without a context.
			result := s.dialer.ConnectAll(ctx, []Target{{Server: "web1"}})[0]
			e := structured(t, result.Err)
			if test.want == exit.SSHNameUnresolved && e.Code == exit.SSHNameTemporary {
				// A machine without a name server that answers cannot tell
				// that a name does not exist.
				test.want, test.wantAttempts = exit.SSHNameTemporary, 4
			}
			if e.Code != test.want || !strings.Contains(e.Cause, test.wantHop) {
				t.Errorf("error: got the code %s and the cause %q, want %s and %q", e.Code, e.Cause, test.want, test.wantHop)
			}
			if result.Attempts != test.wantAttempts {
				t.Errorf("attempts: got %d, want %d", result.Attempts, test.wantAttempts)
			}
			if !endsSoon(s) {
				t.Error("processes of the jump servers: got one that still runs after the failure, want none")
			}
		})
	}
}

// endsSoon reports whether no process is left whose working directory is
// the runtime directory of the site, within a short time.
func endsSoon(s *site) bool {
	for range 100 {
		if len(processesIn(s.dialer.runtime.Path())) == 0 {
			return true
		}
		time.Sleep(50 * time.Millisecond)
	}
	return false
}

// processesIn returns the processes of the account whose working directory
// is the given one.
func processesIn(directory string) []int {
	// The system names the directory with every link resolved, and one that
	// was removed with a remark behind its name.
	if parent, err := filepath.EvalSymlinks(filepath.Dir(directory)); err == nil {
		directory = filepath.Join(parent, filepath.Base(directory))
	}
	links, err := filepath.Glob("/proc/[0-9]*/cwd")
	if err != nil {
		return nil
	}
	var found []int
	for _, link := range links {
		if target, err := os.Readlink(link); err != nil || strings.TrimSuffix(target, " (deleted)") != directory {
			continue
		}
		if pid, err := strconv.Atoi(filepath.Base(filepath.Dir(link))); err == nil {
			found = append(found, pid)
		}
	}
	return found
}

// Spec: HST-015, HST-042
func (w *world) testJumpServerInterrupted(t *testing.T) {
	t.Parallel()
	r := w.startRoute(context.Background(), t, [2]int{2313, 2314})
	r.second.Freeze(context.Background(), t)
	s := w.jumpSite(t, Settings{ConnectTimeout: time.Minute}, r.server, r.trusted())
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if _, err := s.dialer.Connect(ctx, Target{Server: "web1"}); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Connect: got the error %v, want one that wraps context.DeadlineExceeded", err)
	}
	if !endsSoon(s) {
		t.Error("processes of the jump servers: got one that still runs after the attempt was given up, want none")
	}
}

// One address can lead to two hops of a route. OpenSSH selects a section
// by the name of the host alone, so the jump server has a name of its own.
//
// Spec: HST-011, HST-015, HST-024
func (w *world) testJumpServerWithOneHost(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	last := w.server.StartSSHService(ctx, t, "127.0.0.1", 2315)
	r := jumpRoute{
		server: Server{Name: "web1", Host: "127.0.0.1", User: w.server.Account, Port: last.Port, Jump: []Hop{{Host: w.server.Address, User: w.server.Account, Port: w.server.Port}}},
		keys:   []string{w.server.HostKey, last.HostKey},
	}
	s := w.jumpSite(t, Settings{}, r.server, r.trusted())
	stdout, _, err := output(ctx, t, s.connect(ctx), remoteConnection, nil)
	if err != nil || !strings.HasSuffix(stdout, " 127.0.0.1 2315\n") {
		t.Errorf("connection that the server sees: got %q and the error %v, want the port 2315", stdout, err)
	}
}

// The process of a jump server takes its options from the generated file
// alone. An SSH configuration of the operator that loosens every
// protection is read after it and changes none for any hop. The client
// runs inside the test server, so that no file of the account that runs
// the tests is read.
//
// Spec: HST-011, HST-012, HST-015, HST-016, HST-019
func (w *world) testJumpServerOptions(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	server := Server{Name: "web1", Host: "web1.example.com", User: "deploy", Jump: []Hop{{Host: "one.example.com", User: "ops"}, {Host: "two.example.com", User: "ops", Port: 2200}}}
	configuration, err := NewConfiguration(Settings{Profile: ProfileOperator}, []Server{server})
	if err != nil {
		t.Fatalf("NewConfiguration: got the error %v, want none", err)
	}
	const folder = "/tmp/starshift-test-options"
	w.server.Exec(ctx, t, "install", "--directory", "--mode", "0755", "--", folder)
	hostile := `Host *
    StrictHostKeyChecking no
    UpdateHostKeys yes
    CheckHostIP yes
    VerifyHostKeyDNS yes
    PreferredAuthentications password,keyboard-interactive
    PubkeyAuthentication no
    PasswordAuthentication yes
    KbdInteractiveAuthentication yes
    GSSAPIAuthentication yes
    GSSAPIDelegateCredentials yes
    HostbasedAuthentication yes
    ForwardAgent yes
    ForwardX11 yes
    Tunnel yes
    LocalForward 8080 localhost:80
    ClearAllForwardings no
    PermitLocalCommand yes
    LocalCommand touch /tmp/starshift-test-local-command
    ControlMaster auto
    ControlPath /tmp/starshift-test-%C
    ControlPersist yes
    NoHostAuthenticationForLocalhost yes
    HostKeyAlias another
    ProxyCommand none
    User root
    Port 2
`
	w.server.ExecInput(ctx, t, hostile, "install", "--mode", "0644", "--", "/dev/stdin", folder+"/operator")
	content := strings.ReplaceAll(string(configuration.Content("web1")), "Include "+systemConfiguration, "Include "+folder+"/operator")
	if !strings.Contains(content, folder+"/operator") {
		t.Fatalf("generated file: got\n%s\nwant an Include of the system-wide configuration", content)
	}
	w.server.ExecInput(ctx, t, content, "install", "--mode", "0644", "--", "/dev/stdin", folder+"/ssh_config")

	hops := server.hops()
	wantUser, wantPort := []string{"ops", "ops", "deploy"}, []string{"2", "2200", "2"}
	for i, h := range hops {
		// The arguments are those with which the client starts the process
		// of a jump server.
		arguments := []string{"ssh", "-G", "-F", folder + "/ssh_config", "--", h.operand()}
		text := w.server.Exec(ctx, t, arguments...)
		got := map[string]string{}
		for line := range strings.Lines(text) {
			key, value, _ := strings.Cut(strings.TrimSpace(line), " ")
			if _, known := got[key]; !known {
				got[key] = value
			}
		}
		want := map[string]string{
			"stricthostkeychecking":            "true",
			"updatehostkeys":                   "false",
			"checkhostip":                      "no",
			"verifyhostkeydns":                 "false",
			"preferredauthentications":         "publickey",
			"pubkeyauthentication":             "true",
			"passwordauthentication":           "no",
			"kbdinteractiveauthentication":     "no",
			"gssapiauthentication":             "no",
			"gssapidelegatecredentials":        "no",
			"hostbasedauthentication":          "no",
			"forwardagent":                     "no",
			"forwardx11":                       "no",
			"tunnel":                           "false",
			"clearallforwardings":              "yes",
			"permitlocalcommand":               "no",
			"controlmaster":                    "false",
			"nohostauthenticationforlocalhost": "no",
			"batchmode":                        "yes",
			"user":                             wantUser[i],
			"port":                             wantPort[i],
			"connecttimeout":                   strconv.Itoa(Settings{}.hopTimeoutSeconds(h)),
		}
		if identifier := h.identifier(); identifier != "" {
			want["hostkeyalias"] = identifier
		}
		for option, value := range want {
			if got[option] != value {
				t.Errorf("hop %d, option %s: got %q, want %q", i+1, option, got[option], value)
			}
		}
		if _, set := got["localforward"]; set {
			t.Errorf("hop %d: got a local forwarding, want none", i+1)
		}
		if path, set := got["controlpath"]; set && path != "none" {
			t.Errorf("hop %d: got the control path %q, want none", i+1, path)
		}
	}
}
