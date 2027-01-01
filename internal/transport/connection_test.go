package transport

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/exit"
)

// The placeholders are written in the golden files in place of the
// runtime directory, of the project root and of the folder of the
// system-wide known hosts files of a test, which have other names in
// every run.
const (
	placeholder        = "<runtime directory>"
	projectPlaceholder = "<project root>"
	systemPlaceholder  = "<system files>"
)

// goldenArguments compares an argument list of a client of the fake with
// a golden file.
func goldenArguments(t *testing.T, name string, f *fake, arguments []string) {
	t.Helper()
	lines := make([]string, 0, len(arguments))
	for _, argument := range arguments {
		argument = strings.ReplaceAll(argument, f.runtime.Path(), placeholder)
		argument = strings.ReplaceAll(argument, f.system, systemPlaceholder)
		if f.project != "" {
			argument = strings.ReplaceAll(argument, f.project, projectPlaceholder)
		}
		lines = append(lines, argument)
	}
	golden(t, "arguments/"+name+".golden", []byte(strings.Join(lines, "\n")+"\n"))
}

// forwardings returns the options of an argument list that ask for a
// forwarding.
func forwardings(arguments []string) []string {
	var found []string
	for _, argument := range arguments {
		if argument == "--" {
			break
		}
		if argument == "-R" || argument == "-L" || argument == "-D" || argument == "-W" || argument == "-A" || argument == "-X" || argument == "-Y" || argument == "-w" {
			found = append(found, argument)
		}
	}
	return found
}

// Spec: HST-011, HST-012, HST-016, HST-017, HST-018, HST-023, SEC-016
func TestConnect_Arguments(t *testing.T) {
	servers := []Server{
		{Name: "web1", Host: "203.0.113.10", User: "deploy", Port: 2222, IdentityFile: keyFile(t)},
		{Name: "db1", Host: "2001:db8::20", User: "admin"},
	}
	tests := []struct {
		name     string
		settings Settings
		server   string
		agent    bool
		trusted  sources
		wantEnv  []string
	}{
		{
			name:     "master_without_terminal",
			settings: Settings{Profile: ProfileIsolated},
			server:   "web1",
		},
		{
			name:     "master_with_terminal_and_agent",
			settings: Settings{Profile: ProfileOperator, Interactive: true},
			server:   "web1",
			agent:    true,
			wantEnv:  []string{"SSH_AUTH_SOCK=/run/user/1000/agent.sock"},
		},
		{
			name:     "master_ipv6",
			settings: Settings{Profile: ProfileIsolated},
			server:   "db1",
		},
		{
			name:     "master_with_known_hosts_files",
			settings: Settings{Profile: ProfileIsolated},
			server:   "web1",
			trusted:  sources{knownHosts: exampleLine(t, "web1.example.com", 1) + "\n"},
		},
		{
			name:     "master_of_the_operator_with_known_hosts_files",
			settings: Settings{Profile: ProfileOperator},
			server:   "web1",
			trusted:  sources{knownHosts: exampleLine(t, "web1.example.com", 1) + "\n"},
		},
		{
			name:     "master_without_trust_sources",
			settings: Settings{Profile: ProfileIsolated},
			server:   "web1",
			trusted:  sources{noProject: true},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			f := newFake(t, behaviour{}, test.settings, servers, test.trusted)
			connection, err := f.dialer.Connect(context.Background(), Target{Server: test.server, Agent: test.agent})
			if err != nil {
				t.Fatalf("Connect: got the error %v, want none", err)
			}
			f.note(connection)
			opened := f.opening()
			if len(opened) != 1 {
				t.Fatalf("starts of the client that open a connection: got %d, want 1", len(opened))
			}
			got := opened[0]
			goldenArguments(t, test.name, f, got.Args)

			// The generated file, the enforced options and the destination.
			interactive := test.settings.Interactive
			want := append([]string{"-F", generatedFile(t, f, got.Args)}, wantCommandLine(interactive)...)
			if !slices.Equal(got.Args[:len(want)], want) {
				t.Errorf("start of the arguments: got %q, want the generated file and the enforced options, %q", got.Args[:len(want)], want)
			}
			destination := f.dialer.configuration.servers[test.server].Host
			if n := len(got.Args); got.Args[n-2] != "--" || got.Args[n-1] != destination {
				t.Errorf("end of the arguments: got %q, want \"--\" and the destination %s", got.Args[n-2:], destination)
			}
			// The destination stands after the separator only, where it is
			// never read as an option.
			if separator := slices.Index(got.Args, "--"); separator != len(got.Args)-2 {
				t.Errorf("arguments: got -- at %d of %q, want it once, before the destination", separator, got.Args)
			}
			for _, argument := range got.Args[:len(got.Args)-2] {
				if strings.Contains(argument, destination) {
					t.Errorf("argument %q before --: want no address of the server", argument)
				}
			}
			if found := forwardings(got.Args); len(found) != 0 {
				t.Errorf("forwardings: got %q, want none", found)
			}

			// The control socket: in the runtime directory, under a short
			// name that is not derived from the server.
			socket := argumentAfter(got.Args, "-S")
			if !recordedIn(t, got.Dir, f.runtime.Path()) {
				t.Errorf("working directory of the client: got %s, want the runtime directory %s", got.Dir, f.runtime.Path())
			}
			if socket == "" || len(socket) > maxSocketName || strings.ContainsAny(socket, "/%~$") || strings.Contains(socket, destination) || strings.Contains(socket, test.server) {
				t.Errorf("control socket: got %q, want a short name in the runtime directory that is not derived from the server", socket)
			}
			// The client reaches the socket by its name from the runtime
			// directory, so the path that it uses stays within 100 bytes
			// however long the path of the runtime directory is.
			if len(socket) > 100 || !exists(t, filepath.Join(f.runtime.Path(), socket)) {
				t.Errorf("control socket: got the path %q of %d bytes, want at most 100 bytes and the socket in the runtime directory", socket, len(socket))
			}
			for _, option := range []string{"ControlMaster=yes", "ControlPersist=55"} {
				if !slices.Contains(got.Args, option) {
					t.Errorf("arguments: got %q, want the option %s", got.Args, option)
				}
			}

			// The environment of the client.
			wantEnv := append([]string{"PATH=" + f.directory, "HOME=/home/operator", "USER=operator", "LOGNAME=operator"}, test.wantEnv...)
			if !slices.Equal(got.Env, wantEnv) {
				t.Errorf("environment of the client: got %q, want %q", got.Env, wantEnv)
			}
		})
	}
}

// Spec: HST-016
func TestForwardingArguments(t *testing.T) {
	f := newFake(t, behaviour{}, Settings{}, exampleServers(1))
	connection := f.connect("web1")

	tests := []struct {
		name   string
		port   int
		cancel bool
		want   []string
	}{
		{
			name: "forward",
			port: 5555,
			want: []string{"-F", "none", "-S", connection.name, "-O", "forward", "-R", "127.0.0.1:5555:127.0.0.1:5555", "--", "203.0.113.10"},
		},
		{
			name:   "cancel",
			port:   5555,
			cancel: true,
			want:   []string{"-F", "none", "-S", connection.name, "-O", "cancel", "-R", "127.0.0.1:5555:127.0.0.1:5555", "--", "203.0.113.10"},
		},
		{
			name: "lowest_port",
			port: 1,
			want: []string{"-F", "none", "-S", connection.name, "-O", "forward", "-R", "127.0.0.1:1:127.0.0.1:1", "--", "203.0.113.10"},
		},
		{
			name: "highest_port",
			port: 65535,
			want: []string{"-F", "none", "-S", connection.name, "-O", "forward", "-R", "127.0.0.1:65535:127.0.0.1:65535", "--", "203.0.113.10"},
		},
		{name: "port_zero", port: 0},
		{name: "negative_port", port: -5555},
		{name: "port_above_the_range", port: 65536},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := connection.forwardingArguments(test.port, test.cancel)
			if test.want == nil {
				if err == nil || got != nil {
					t.Errorf("forwardingArguments: got %q and the error %v, want no arguments and an error", got, err)
				}
				return
			}
			if err != nil || !slices.Equal(got, test.want) {
				t.Fatalf("forwardingArguments: got %q and the error %v, want %q", got, err, test.want)
			}
			if _, err := f.dialer.control(context.Background(), got); err != nil {
				t.Fatalf("control command: got the error %v, want none", err)
			}
			all := starts(t, f.directory)
			last := all[len(all)-1]
			if !slices.Equal(last.Args, test.want) || !recordedIn(t, last.Dir, f.runtime.Path()) {
				t.Errorf("control command: got the arguments %q in %s, want %q in the runtime directory", last.Args, last.Dir, test.want)
			}
			if want := []string{"PATH=" + f.directory, "HOME=/home/operator", "USER=operator", "LOGNAME=operator"}; !slices.Equal(last.Env, want) {
				t.Errorf("environment of the control command: got %q, want %q", last.Env, want)
			}
		})
	}

	// No other process of the invocation carries a forwarding.
	forwarding := 0
	for _, r := range starts(t, f.directory) {
		found := forwardings(r.Args)
		if len(found) == 0 {
			continue
		}
		forwarding++
		spec := argumentAfter(r.Args, "-R")
		if !slices.Equal(found, []string{"-R"}) || !strings.HasPrefix(spec, "127.0.0.1:") || !strings.Contains(spec, ":127.0.0.1:") || argumentAfter(r.Args, "-F") != "none" {
			t.Errorf("process with a forwarding: got %q, want one -R between loopback addresses and -F none", r.Args)
		}
	}
	if forwarding != 4 {
		t.Errorf("processes with a forwarding: got %d, want the 4 control commands of this test", forwarding)
	}
}

// Spec: HST-017
func TestConnection_Close(t *testing.T) {
	t.Run("orderly", func(t *testing.T) {
		f := newFake(t, behaviour{}, Settings{}, exampleServers(2))
		first, second := f.connect("web1"), f.connect("web2")
		if first.name == second.name {
			t.Errorf("control sockets: got %q for both servers, want one for each", first.name)
		}
		if err := syscall.Kill(first.pid, 0); err != nil {
			t.Fatalf("master process %d: got %v, want a running process", first.pid, err)
		}
		if err := first.Close(context.Background()); err != nil {
			t.Fatalf("Close: got the error %v, want none", err)
		}
		if !processGone(first.pid) {
			t.Errorf("master process %d: got a running process after Close, want none", first.pid)
		}
		all := starts(t, f.directory)
		if last := all[len(all)-1]; !slices.Equal(last.Args, []string{"-F", "none", "-S", first.name, "-O", "exit", "--", "203.0.113.10"}) {
			t.Errorf("last start of the client: got %q, want the control command that asks the master to exit", last.Args)
		}
		for _, name := range []string{first.name, first.name + ".log"} {
			if exists(t, filepath.Join(f.runtime.Path(), name)) {
				t.Errorf("file %s of the closed connection: got one, want none", name)
			}
		}
		if err := syscall.Kill(second.pid, 0); err != nil {
			t.Errorf("master process of the other server: got %v, want a running process", err)
		}
		if err := first.Close(context.Background()); err != nil {
			t.Errorf("second Close: got the error %v, want none", err)
		}
		// The dialer closes the other connection, also with a context
		// that has ended, and removes the runtime directory.
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if err := f.dialer.Close(ctx); err != nil {
			t.Errorf("Close of the dialer: got the error %v, want none", err)
		}
		if !processGone(second.pid) {
			t.Errorf("master process %d: got a running process after Close of the dialer, want none", second.pid)
		}
		if exists(t, f.runtime.Path()) {
			t.Errorf("runtime directory: got one after Close of the dialer, want none")
		}
		if err := f.dialer.Close(context.Background()); err != nil {
			t.Errorf("second Close of the dialer: got the error %v, want none", err)
		}
	})
	t.Run("master_that_does_not_exit", func(t *testing.T) {
		f := newFake(t, behaviour{IgnoreExit: true}, Settings{}, exampleServers(1))
		f.dialer.grace = 200 * time.Millisecond
		connection := f.connect("web1")
		if err := connection.Close(context.Background()); err != nil {
			t.Fatalf("Close: got the error %v, want none", err)
		}
		if !processGone(connection.pid) {
			t.Errorf("master process %d: got a running process after Close, want it terminated", connection.pid)
		}
	})
}

// Spec: HST-041
func TestConnection_Lost(t *testing.T) {
	f := newFake(t, behaviour{}, Settings{}, exampleServers(1))
	f.dialer.check = 50 * time.Millisecond
	connection := f.connect("web1")
	select {
	case <-connection.Lost():
		t.Fatalf("Lost: got a closed channel for a running master, want an open one")
	case <-time.After(300 * time.Millisecond):
	}
	if err := syscall.Kill(connection.pid, syscall.SIGKILL); err != nil {
		t.Fatalf("killing the master: %v", err)
	}
	select {
	case <-connection.Lost():
	case <-time.After(10 * time.Second):
		t.Fatalf("Lost: got an open channel 10s after the master ended, want a closed one")
	}
	var lost *ConnectionLostError
	if _, err := connection.Start(context.Background(), remoteCommand(t)); !errors.As(err, &lost) || lost.Server != "web1" {
		t.Errorf("Start on the lost connection: got %v, want a lost connection to web1", err)
	}
	before := len(starts(t, f.directory))
	if _, err := connection.Start(context.Background(), remoteCommand(t)); !errors.As(err, &lost) {
		t.Errorf("second Start on the lost connection: got %v, want a lost connection", err)
	}
	if got := len(starts(t, f.directory)); got != before {
		t.Errorf("starts of the client for a session of the lost connection: got %d, want none", got-before)
	}

	// The connection is restored by a new Connect, which closes the lost one.
	restored := f.connect("web1")
	if restored == connection || restored.name == connection.name {
		t.Errorf("restored connection: got the lost one, want a new connection with a socket of its own")
	}
}

// Spec: HST-041
func TestConnectionLostError_Structured(t *testing.T) {
	lost := &ConnectionLostError{Server: "web1"}
	if !strings.Contains(lost.Error(), "web1") {
		t.Errorf("Error: got %q, want the server", lost.Error())
	}
	tests := []struct {
		name       string
		changed    bool
		lastChange string
		class      exit.Class
		commands   []string
	}{
		{name: "nothing_changed", class: exit.Refused, commands: []string{""}},
		{name: "changed", changed: true, lastChange: "create the container of the service web", class: exit.Partial, commands: []string{"starshift status", "starshift recover"}},
		{name: "changed_without_a_named_change", changed: true, class: exit.Partial, commands: []string{"starshift status", "starshift recover"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			e := structured(t, lost.Structured(test.changed, test.lastChange))
			if e.Code != exit.SSHConnectionLost || e.Class != test.class || e.Scope.Server != "web1" || !strings.Contains(e.Message, "web1") {
				t.Errorf("error: got %+v, want the code %s, the class %d and the server web1", e, exit.SSHConnectionLost, test.class)
			}
			var commands []string
			for _, next := range e.Next {
				commands = append(commands, next.Command)
			}
			if !slices.Equal(commands, test.commands) {
				t.Errorf("commands of the next actions: got %q, want %q", commands, test.commands)
			}
			if !strings.Contains(e.Observed, test.lastChange) {
				t.Errorf("observed state: got %q, want the last change attempted, %q", e.Observed, test.lastChange)
			}
			if test.changed && !strings.Contains(e.Observed, "not sent again") {
				t.Errorf("observed state: got %q, want the statement that the request was not sent again", e.Observed)
			}
		})
	}
}

// Spec: HST-017
func TestConnect_ControlSocket(t *testing.T) {
	tests := []struct {
		name string
		log  string
		hang bool
	}{
		{name: "path_too_long", log: "unix_listener: path \"c1.KxeWExu1BZYf1CC6\" too long for Unix domain socket\r\n"},
		{name: "not_created", log: "unix_listener: cannot bind to path c1.KxeWExu1BZYf1CC6: Permission denied\r\n"},
		{name: "client_continues_without_the_socket", log: "ControlSocket c1 already exists, disabling multiplexing\r\n", hang: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			f := newFake(t, behaviour{Attempts: []attempt{{Log: establishedLog + test.log, Status: 255, Hang: test.hang}}}, Settings{}, exampleServers(1))
			begin := time.Now()
			_, err := f.dialer.Connect(context.Background(), Target{Server: "web1"})
			e := structured(t, err)
			if e.Code != exit.SSHControlSocket || e.Class != exit.Refused {
				t.Errorf("error: got the code %s and the class %d, want %s and %d", e.Code, e.Class, exit.SSHControlSocket, exit.Refused)
			}
			if path := filepath.Join(f.runtime.Path(), "c1"); !strings.Contains(e.Cause, path) || !strings.Contains(e.Cause, strings.TrimSpace(test.log)[:20]) {
				t.Errorf("cause: got %q, want the path %s and the reason", e.Cause, path)
			}
			if elapsed := time.Since(begin); elapsed > 20*time.Second {
				t.Errorf("end of the attempt: got %s, want an end at once", elapsed.Round(time.Millisecond))
			}
			if got := len(f.opening()); got != 1 {
				t.Errorf("attempts: got %d, want 1", got)
			}
		})
	}
}

func TestParseMasterPID(t *testing.T) {
	tests := []struct {
		name   string
		output string
		want   int
		ok     bool
	}{
		{name: "answer_of_the_client", output: "Master running (pid=1368931)\r\n", want: 1368931, ok: true},
		{name: "after_another_line", output: "warning\r\nMaster running (pid=42)\r\n", want: 42, ok: true},
		{name: "empty", output: ""},
		{name: "socket_missing", output: "Control socket connect(c1): No such file or directory\r\n"},
		{name: "no_number", output: "Master running (pid=)\r\n"},
		{name: "not_a_number", output: "Master running (pid=12a)\r\n"},
		{name: "negative", output: "Master running (pid=-12)\r\n"},
		{name: "first_process", output: "Master running (pid=1)\r\n"},
		{name: "zero", output: "Master running (pid=0)\r\n"},
		{name: "too_long", output: "Master running (pid=12345678901234567890)\r\n"},
		{name: "not_closed", output: "Master running (pid=42"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, ok := parseMasterPID(test.output)
			if got != test.want || ok != test.ok {
				t.Errorf("parseMasterPID(%q): got %d, %t, want %d, %t", test.output, got, ok, test.want, test.ok)
			}
		})
	}
}
