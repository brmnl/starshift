package transport

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/exit"
)

// What the processes of the jump servers write, as OpenSSH 8.9 and 10.0
// wrote it with -v, reduced to the lines that are read.
const (
	startedTwoLog = "debug1: Setting implicit ProxyCommand from ProxyJump: ssh -J one -F ./ssh_config.web1 -v -W '[%h]:%p' two\r\n"
	// reachedOne and reachedTwo are the lines of a jump server whose
	// authentication has not completed.
	reachedOne = "debug1: Connecting to one [192.0.2.1] port 22.\r\ndebug1: Connection established.\r\n" +
		"debug1: Remote protocol version 2.0, remote software version OpenSSH_9.2p1\r\ndebug1: Authenticating to one:22 as 'ops'\r\n"
	reachedTwo   = "debug1: Remote protocol version 2.0, remote software version OpenSSH_9.2p1\r\ndebug1: Authenticating to two:22 as 'ops'\r\n"
	passedOne    = reachedOne + "Authenticated to one ([192.0.2.1]:22) using \"publickey\".\r\n"
	passedTwo    = reachedTwo + "Authenticated to two (via proxy) using \"publickey\".\r\n"
	serverKeyLog = "debug1: Server host key: ssh-ed25519 SHA256:c5PqJlbdgPWWmAsaA99mVoHkGgQ/sto8IyE+BdUt/r0\r\n"
	// versionLog96 is the first line that the client 9.6 of Ubuntu 24.04
	// writes with -v. It has no prefix of a debug line (F-2907).
	versionLog96 = "OpenSSH_9.6p1 Ubuntu-3ubuntu13.20, OpenSSL 3.0.13 30 Jan 2024\r\n"
	// closedEcho is what the process behind a failed one adds.
	closedEcho = "kex_exchange_identification: Connection closed by remote host\r\nConnection closed by UNKNOWN port 65535\r\n"
)

// twoJumps returns a server behind the jump servers one and two.
func twoJumps() []Server {
	return []Server{{Name: "web1", Host: "10.0.0.10", User: "deploy", Jump: []Hop{{Host: "one", User: "ops"}, {Host: "two", User: "ops"}}}}
}

// Spec: HST-015, HST-025, HST-026, HST-040, HST-052
func TestConnect_FailureOfAHop(t *testing.T) {
	tests := []struct {
		name string
		// jumps is what the processes of the jump servers write, and own
		// what the client of the server writes.
		jumps string
		own   string
		want  exit.Code
		// wantHop is how the error names the hop, and wantRetry how a
		// retry names it. It is empty for a failure that is not retried.
		wantHop   string
		wantRetry string
	}{
		{name: "first_refused", jumps: startedTwoLog + "ssh: connect to host 192.0.2.1 port 22: Connection refused\r\n" + closedEcho, own: closedEcho, want: exit.SSHRefused, wantHop: "the jump server one of the server web1, hop 1 of 3", wantRetry: "one (hop 1 of 3)"},
		{name: "first_name_unknown", jumps: startedTwoLog + "ssh: Could not resolve hostname one: Name or service not known\r\n" + closedEcho, own: closedEcho, want: exit.SSHNameUnresolved, wantHop: "the jump server one of the server web1, hop 1 of 3"},
		{name: "first_key_refused", jumps: startedTwoLog + reachedOne + "ops@one: Permission denied (publickey).\r\n" + closedEcho, own: closedEcho, want: exit.SSHAuthentication, wantHop: "the jump server one of the server web1, hop 1 of 3"},
		{name: "second_key_refused", jumps: startedTwoLog + passedOne + reachedTwo + "ops@two: Permission denied (publickey).\r\nKilled by signal 1.\r\n", own: closedEcho, want: exit.SSHAuthentication, wantHop: "the jump server two of the server web1, hop 2 of 3"},
		{name: "second_host_key_unknown", jumps: startedTwoLog + passedOne + reachedTwo + "No ED25519 host key is known for one_22__two_22 and you have requested strict checking.\r\nHost key verification failed.\r\n", own: closedEcho, want: exit.SSHHostKeyUnknown, wantHop: "the jump server two of the server web1, hop 2 of 3"},
		// A client without a known hosts file of the user states an unknown
		// key with its last message alone.
		{name: "first_host_key_unknown_without_a_reason", jumps: startedTwoLog + reachedOne + serverKeyLog + "Host key verification failed.\r\n" + closedEcho, own: closedEcho, want: exit.SSHHostKeyUnknown, wantHop: "the jump server one of the server web1, hop 1 of 3"},
		{name: "server_host_key_unknown_without_a_reason", jumps: startedTwoLog + passedOne + passedTwo, own: "debug1: Remote protocol version 2.0, remote software version OpenSSH_9.2p1\r\n" + serverKeyLog + "Host key verification failed.\r\n", want: exit.SSHHostKeyUnknown, wantHop: "the server web1, hop 3 of 3"},
		{name: "second_with_a_revoked_key", jumps: startedTwoLog + passedOne + reachedTwo + "Host key ED25519 SHA256:AAAA was revoked and you have requested strict checking.\r\nHost key verification failed.\r\n", own: closedEcho, want: exit.SSHHostKeyRevoked, wantHop: "the jump server two of the server web1, hop 2 of 3"},
		{name: "second_refused_behind_the_first", jumps: startedTwoLog + passedOne + "channel 0: open failed: connect failed: Connection refused\r\nstdio forwarding failed\r\n" + closedEcho, own: closedEcho, want: exit.SSHRefused, wantHop: "the jump server two of the server web1, hop 2 of 3", wantRetry: "two (hop 2 of 3)"},
		{name: "second_name_unknown_to_the_first", jumps: startedTwoLog + passedOne + "channel 0: open failed: connect failed: Name or service not known\r\nstdio forwarding failed\r\n" + closedEcho, own: closedEcho, want: exit.SSHNameUnresolved, wantHop: "the jump server two of the server web1, hop 2 of 3"},
		{name: "first_relays_nothing", jumps: startedTwoLog + passedOne + "channel 0: open failed: administratively prohibited: open failed\r\nstdio forwarding failed\r\n" + closedEcho, own: closedEcho, want: exit.SSHForwardingDenied, wantHop: "the jump server one of the server web1, hop 1 of 3"},
		{name: "second_relays_nothing", jumps: startedTwoLog + passedOne + passedTwo + "channel 0: open failed: administratively prohibited: open failed\r\nstdio forwarding failed\r\n", own: closedEcho, want: exit.SSHForwardingDenied, wantHop: "the jump server two of the server web1, hop 2 of 3"},
		{name: "second_closes_at_once", jumps: startedTwoLog + passedOne + closedEcho, own: closedEcho, want: exit.SSHClosedEarly, wantHop: "the jump server two of the server web1, hop 2 of 3", wantRetry: "two (hop 2 of 3)"},
		{name: "server_refused_behind_the_second", jumps: startedTwoLog + passedOne + passedTwo + "channel 0: open failed: connect failed: Connection refused\r\nstdio forwarding failed\r\n", own: closedEcho, want: exit.SSHRefused, wantHop: "the server web1, hop 3 of 3", wantRetry: "web1"},
		{name: "server_unreachable_from_the_second", jumps: startedTwoLog + passedOne + passedTwo + "channel 0: open failed: connect failed: No route to host\r\nstdio forwarding failed\r\n", own: closedEcho, want: exit.SSHUnreachable, wantHop: "the server web1, hop 3 of 3"},
		{name: "server_closes_at_once", jumps: startedTwoLog + passedOne + passedTwo, own: closedEcho, want: exit.SSHClosedEarly, wantHop: "the server web1, hop 3 of 3", wantRetry: "web1"},
		{name: "server_refuses_the_key", jumps: startedTwoLog + passedOne + passedTwo, own: "debug1: Remote protocol version 2.0, remote software version OpenSSH_9.2p1\r\n" + deniedLog, want: exit.SSHAuthentication, wantHop: "the server web1, hop 3 of 3"},
		{name: "server_with_a_changed_key", jumps: startedTwoLog + passedOne + passedTwo, own: "Host key for one_22__two_22__10.0.0.10_22 has changed and you have requested strict checking.\r\nHost key verification failed.\r\n", want: exit.SSHHostKeyChanged, wantHop: "the server web1, hop 3 of 3"},
		{name: "reason_that_is_not_recognised", jumps: startedTwoLog + passedOne + reachedTwo + "something new\r\n", own: closedEcho, want: exit.SSHUnclassified, wantHop: "the jump server two of the server web1, hop 2 of 3"},
	}
	// Each failure is the same with a client that writes its version as a
	// message: one line for each process, at the start of its log.
	for _, test := range slices.Clone(tests) {
		test.name += "_with_client_9.6"
		test.jumps = versionLog96 + strings.Replace(test.jumps, startedTwoLog, startedTwoLog+versionLog96, 1)
		test.own = versionLog96 + test.own
		tests = append(tests, test)
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			f := newFake(t, behaviour{Attempts: []attempt{{Log: test.own, JumpLog: test.jumps, Status: 255}}}, Settings{}, twoJumps())
			result := f.dialer.ConnectAll(context.Background(), []Target{{Server: "web1"}})[0]
			e := structured(t, result.Err)
			if e.Code != test.want || e.Class != exit.Refused || e.Scope.Server != "web1" {
				t.Errorf("error: got the code %s, the class %d and the server %q, want %s, %d and web1 (cause %q)", e.Code, e.Class, e.Scope.Server, test.want, exit.Refused, e.Cause)
			}
			if !strings.Contains(e.Cause, test.wantHop) {
				t.Errorf("cause: got %q, want the hop as %q", e.Cause, test.wantHop)
			}
			wantAttempts := 1
			if test.wantRetry != "" {
				wantAttempts = 4
			}
			if result.Attempts != wantAttempts {
				t.Errorf("attempts: got %d, want %d", result.Attempts, wantAttempts)
			}
			f.mu.Lock()
			defer f.mu.Unlock()
			for _, retry := range f.retries {
				if retry.Hop != test.wantRetry || retry.Server != "web1" {
					t.Errorf("retry: got the hop %q of the server %q, want %q of web1", retry.Hop, retry.Server, test.wantRetry)
				}
			}
			names, err := fs.Glob(os.DirFS(f.runtime.Path()), "*.log")
			if err != nil || len(names) > 0 {
				t.Errorf("logs after the failure: got %q and the error %v, want none", names, err)
			}
		})
	}
}

// Spec: HST-011, HST-012, HST-015, HST-017, HST-024
func TestConnect_BehindJumpServers(t *testing.T) {
	for _, profile := range []Profile{ProfileIsolated, ProfileOperator} {
		t.Run(profile.String(), func(t *testing.T) {
			f := newFake(t, behaviour{Attempts: []attempt{{JumpLog: startedTwoLog + passedOne + passedTwo}}}, Settings{Profile: profile}, twoJumps(),
				sources{knownHosts: exampleLine(t, "one", 1) + "\n"})
			connection := f.connect("web1")

			// What the processes of the jump servers reported.
			want := []PassedHop{{Host: "one", Port: 22, Account: "ops"}, {Host: "two", Port: 22, Account: "ops"}}
			if got := connection.Jumps(); !slices.Equal(got, want) {
				t.Errorf("jump servers: got %+v, want %+v", got, want)
			}

			records := f.opening()
			if len(records) != 1 {
				t.Fatalf("starts that open a connection: got %d, want 1", len(records))
			}
			if got := argumentAfter(records[0].Args, "-F"); got != "./ssh_config.web1" || !recordedIn(t, records[0].Dir, f.runtime.Path()) {
				t.Errorf("generated file: got %q in %s, want it relative to the runtime directory %s", got, records[0].Dir, f.runtime.Path())
			}
			if !slices.Contains(records[0].Args, "-v") {
				t.Errorf("arguments: got %q, want -v, with which the processes of the jump servers state what they do", records[0].Args)
			}

			// The file holds the trust sources of every hop when the first
			// client that opens a connection reads it.
			content, err := fs.ReadFile(os.DirFS(f.runtime.Path()), "ssh_config.web1")
			if err != nil {
				t.Fatalf("reading the generated file: %v", err)
			}
			directives, err := parseConfiguration(content)
			if err != nil {
				t.Fatalf("generated file: %v", err)
			}
			for _, h := range f.dialer.configuration.servers["web1"].hops() {
				lines, _ := section(directives, directive{"Host", []string{h.operand()}})
				var files []string
				for _, line := range lines {
					if line.keyword == "GlobalKnownHostsFile" {
						files = append(files, line.arguments...)
					}
				}
				if !strings.Contains(strings.Join(files, " "), ".starshift/known_hosts") {
					t.Errorf("trust sources of hop %d: got %q, want the files of starshift", h.index+1, files)
				}
				want := ""
				if profile == ProfileIsolated {
					want = "none"
				}
				if got := value(lines, "UserKnownHostsFile"); got != want {
					t.Errorf("UserKnownHostsFile of hop %d: got %q, want %q", h.index+1, got, want)
				}
			}

			// A session that cannot use the shared connection must not
			// authenticate to the jump servers.
			command, err := NewCommand("true")
			if err != nil {
				t.Fatalf("NewCommand: got the error %v, want none", err)
			}
			if got := connection.sessionArguments("s1.log", command); !slices.Contains(got, "ProxyJump=none") {
				t.Errorf("arguments of a session: got %q, want ProxyJump=none", got)
			}
			all := starts(t, f.directory)

			// With the operator profile every hop is resolved, and the
			// client that does it opens no connection.
			var resolved []string
			for _, r := range all {
				if slices.Contains(r.Args, "-G") {
					resolved = append(resolved, r.Args[len(r.Args)-1])
				}
			}
			wantResolved := []string{"one", "two", "10.0.0.10"}
			if profile == ProfileIsolated {
				wantResolved = nil
			}
			if !slices.Equal(resolved, wantResolved) {
				t.Errorf("hops whose effective configuration was read: got %q, want %q", resolved, wantResolved)
			}
		})
	}
}

// Spec: HST-015, HST-038
func TestConnect_LimitsOfAHop(t *testing.T) {
	tests := []struct {
		name  string
		jumps string
		// authentication and connect are the limits of a hop.
		authentication time.Duration
		connect        time.Duration
		wantHop        string
		wantText       string
		wantAttempts   int
	}{
		{name: "authentication_on_the_second", jumps: startedTwoLog + passedOne + reachedTwo, authentication: 300 * time.Millisecond, connect: time.Minute, wantHop: "the jump server two of the server web1, hop 2 of 3", wantText: "300ms", wantAttempts: 1},
		{name: "authentication_on_the_first", jumps: startedTwoLog + reachedOne, authentication: 300 * time.Millisecond, connect: time.Minute, wantHop: "the jump server one of the server web1, hop 1 of 3", wantText: "300ms", wantAttempts: 1},
		{name: "connection_to_the_server", jumps: startedTwoLog + passedOne + passedTwo, authentication: time.Minute, connect: 300 * time.Millisecond, wantHop: "the server web1, hop 3 of 3", wantText: "--connect-timeout", wantAttempts: 4},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			f := newFake(t, behaviour{Attempts: []attempt{{JumpLog: test.jumps, JumpProcess: true, Hang: true}}}, Settings{}, twoJumps())
			f.dialer.authentication, f.dialer.connectLimit = test.authentication, test.connect
			result := f.dialer.ConnectAll(context.Background(), []Target{{Server: "web1"}})[0]
			e := structured(t, result.Err)
			if e.Code != exit.SSHTimeout || !strings.Contains(e.Cause, test.wantHop) || !strings.Contains(e.Cause+" "+e.Next[0].Action, test.wantText) {
				t.Errorf("error: got the code %s, the cause %q and the next action %q, want %s, the hop %q and %q", e.Code, e.Cause, e.Next[0].Action, exit.SSHTimeout, test.wantHop, test.wantText)
			}
			if result.Attempts != test.wantAttempts {
				t.Errorf("attempts: got %d, want %d", result.Attempts, test.wantAttempts)
			}
			wantNoJumpProcess(t, f)
		})
	}
}

// Spec: HST-015, HST-042
func TestConnect_JumpProcessesOfAnEndedAttempt(t *testing.T) {
	f := newFake(t, behaviour{Attempts: []attempt{{JumpLog: startedTwoLog + reachedOne, JumpProcess: true, Hang: true}}}, Settings{}, twoJumps())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := f.dialer.Connect(ctx, Target{Server: "web1"})
		done <- err
	}()
	deadline := time.Now().Add(20 * time.Second)
	for !exists(t, filepath.Join(f.directory, jumpProcessFile)) {
		if time.Now().After(deadline) {
			t.Fatal("the client started no process for a jump server within 20s")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Errorf("Connect: got the error %v, want one that wraps context.Canceled", err)
	}
	wantNoJumpProcess(t, f)
}

// A client can start a process for a jump server while it is being ended.
//
// Spec: HST-015, HST-042
func TestConnect_JumpProcessesStartedDuringTheEnd(t *testing.T) {
	if !procExists() {
		t.Skip("the processes of a client are found only on a system with a table of processes")
	}
	f := newFake(t, behaviour{Attempts: []attempt{{JumpLog: startedTwoLog + reachedOne, JumpProcesses: true, Hang: true}}}, Settings{}, twoJumps())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := f.dialer.Connect(ctx, Target{Server: "web1"})
		done <- err
	}()
	deadline := time.Now().Add(20 * time.Second)
	for !exists(t, filepath.Join(f.directory, jumpProcessesFile)) {
		if time.Now().After(deadline) {
			t.Fatal("the client started no process for a jump server within 20s")
		}
		time.Sleep(time.Millisecond)
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Errorf("Connect: got the error %v, want one that wraps context.Canceled", err)
	}
	data, err := fs.ReadFile(os.DirFS(f.directory), jumpProcessesFile)
	if err != nil {
		t.Fatal(err)
	}
	left := 0
	deadline = time.Now().Add(5 * time.Second)
	numbers := strings.Fields(string(data))
	for _, number := range numbers {
		pid, err := strconv.Atoi(number)
		if err != nil {
			t.Fatalf("number of a process of a jump server: got %q", number)
		}
		for !processEnded(pid) && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
		}
		if !processEnded(pid) {
			left++
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
	}
	if left > 0 {
		t.Errorf("processes of jump servers after the attempt: got %d of %d still running, want none", left, len(numbers))
	}
}

// Only the processes that write to the log of the attempt are ended, also
// one that is stopped.
//
// Spec: HST-015, HST-042
func TestEndWriters(t *testing.T) {
	if !procExists() {
		t.Skip("the processes that write to a file are found only on a system with a table of processes")
	}
	f := newFake(t, behaviour{}, Settings{}, twoJumps())
	start := func() (*os.File, int) {
		t.Helper()
		file, err := os.CreateTemp(t.TempDir(), "log")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = file.Close() })
		process := exec.Command(f.dialer.client.Path, masterArgument) //nolint:gosec,noctx // The stand-in of this test, which the test ends.
		process.Stderr = file
		if err := process.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = process.Process.Kill(); _ = process.Wait() })
		return file, process.Process.Pid
	}
	log, stopped := start()
	_, other := start()
	if err := syscall.Kill(stopped, syscall.SIGSTOP); err != nil {
		t.Fatal(err)
	}
	endWriters(log)
	if !processGone(stopped) {
		t.Error("stopped process that writes to the log: got a process that still exists, want none")
	}
	if processEnded(other) {
		t.Error("process that writes to another log: got an ended process, want it untouched")
	}
	endWriters(log)
}

// wantNoJumpProcess fails the test when the process that the stand-in
// started last for a jump server still runs. Only on a system with a
// table of processes does the transport find such a process.
func wantNoJumpProcess(t *testing.T, f *fake) {
	t.Helper()
	data, err := fs.ReadFile(os.DirFS(f.directory), jumpProcessFile)
	if err != nil {
		t.Fatalf("number of the process of the jump server: %v", err)
	}
	pid, err := strconv.Atoi(string(data))
	if err != nil {
		t.Fatalf("number of the process of the jump server: got %q", data)
	}
	if !procExists() {
		if process, err := os.FindProcess(pid); err == nil {
			_ = process.Kill()
		}
		return
	}
	if !processGone(pid) {
		t.Errorf("process %d of a jump server: got a running process after the attempt, want none", pid)
	}
}

// Spec: HST-052
func TestSplitHops(t *testing.T) {
	// The operator reaches the first jump server through a further one,
	// which the project does not name.
	further := startedTwoLog + "debug1: Setting implicit ProxyCommand from ProxyJump: ssh -F ./ssh_config.web1 -v -W '[%h]:%p' outer\r\n" +
		"Authenticated to outer ([192.0.2.9]:22) using \"publickey\".\r\n"
	tests := []struct {
		name       string
		log        string
		wantPassed int
	}{
		{name: "nothing", wantPassed: 0},
		{name: "first_reached", log: startedTwoLog + reachedOne, wantPassed: 0},
		{name: "first_passed", log: startedTwoLog + passedOne, wantPassed: 1},
		{name: "both_passed", log: startedTwoLog + passedOne + passedTwo, wantPassed: 2},
		{name: "more_lines_than_hops", log: startedTwoLog + passedOne + passedTwo + passedTwo, wantPassed: 2},
		{name: "jump_server_of_the_operator_passed", log: further, wantPassed: 0},
		{name: "jump_server_of_the_operator_and_the_first_passed", log: further + passedOne, wantPassed: 1},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := splitHops([]byte(test.log), 2)
			if got.passed != test.wantPassed || len(got.of) != 3 {
				t.Errorf("hops: got %d passed and %d texts, want %d and 3", got.passed, len(got.of), test.wantPassed)
			}
		})
	}
}

// Spec: HST-005
func TestConnect_ImplicitRoot(t *testing.T) {
	servers := []Server{
		{Name: "web1", Host: "10.0.0.10", User: "deploy", Jump: []Hop{{Host: "one"}}},
		{Name: "web2", Host: "10.0.0.11"},
		{Name: "web3", Host: "10.0.0.12", User: "root"},
	}
	f := newFake(t, behaviour{Effective: effectiveOutput{Added: "user root\n"}}, Settings{Profile: ProfileOperator}, servers)
	for server, want := range map[string][]string{
		"web1": {"the jump server one of the server web1", "servers.web1.jump"},
		"web2": {"the server web2", "servers.web2.user"},
	} {
		_, err := f.dialer.Connect(context.Background(), Target{Server: server})
		e := structured(t, err)
		if e.Code != exit.SSHImplicitRoot || e.Class != exit.Refused || e.Scope.Server != server {
			t.Errorf("%s: got %+v, want the code %s with the class %d", server, e, exit.SSHImplicitRoot, exit.Refused)
		}
		if !strings.Contains(e.Message, want[0]) || !strings.Contains(e.Next[0].Action, want[1]) {
			t.Errorf("%s: got the message %q and the next action %q, want %q and %q", server, e.Message, e.Next[0].Action, want[0], want[1])
		}
	}
	if got := len(f.opening()); got != 0 {
		t.Errorf("attempts to connect: got %d, want none", got)
	}
	f.connect("web3")
}

func TestDescendantsOf(t *testing.T) {
	parents := map[int]int{2: 1, 10: 2, 11: 10, 12: 11, 13: 10, 20: 2, 30: 31, 31: 30}
	got := descendantsOf(parents, 10)
	slices.Sort(got)
	if want := []int{11, 12, 13}; !slices.Equal(got, want) {
		t.Errorf("descendants of 10: got %v, want %v", got, want)
	}
	if got := descendantsOf(parents, 30); !slices.Equal(got, []int{31}) {
		t.Errorf("descendants of 30 in a table with a cycle: got %v, want 31 once", got)
	}
}

// fetchJumpLog is what the processes of the jump servers write for a
// client that fetches the host key of the server behind both.
const fetchJumpLog = startedTwoLog + passedOne + passedTwo

// Spec: HST-015, HST-022, HST-024, HST-029
func TestFetchHopKeys(t *testing.T) {
	key := exampleKey(t, 7)
	const name = "one_22__two_22__10.0.0.10_22"
	t.Run("server_behind_two_jump_servers", func(t *testing.T) {
		f := newFake(t, behaviour{}, Settings{}, twoJumps(), sources{knownHosts: exampleLine(t, "one", 1) + "\n"})
		program := filepath.Join(f.runtime.Path(), "no-program")
		f.behave(behaviour{Attempts: []attempt{
			{JumpLog: fetchJumpLog, Log: fetchLog(program, name, key), Status: 255},
			{JumpLog: fetchJumpLog, Log: noKeyTypeLog, Status: 255},
		}})
		offer, err := f.dialer.FetchHopKeys(context.Background(), Target{Server: "web1"}, 2)
		if err != nil || offer.Hop != 2 || offer.Name != name || !slices.Equal(offer.Keys, []HostKey{key}) {
			t.Fatalf("FetchHopKeys: got %+v and the error %v, want the one key of the hop 2 under %s", offer, err, name)
		}
		for _, start := range f.fetching() {
			if got := argumentAfter(start.Args, "-F"); got != "./ssh_config.web1.3" || !recordedIn(t, start.Dir, f.runtime.Path()) {
				t.Errorf("generated file: got %q in %s, want ./ssh_config.web1.3 in the runtime directory", got, start.Dir)
			}
		}
		// Only the hops before the one whose key is fetched have trust
		// sources.
		content, err := fs.ReadFile(os.DirFS(f.runtime.Path()), "ssh_config.web1.3")
		if err != nil {
			t.Fatalf("reading the generated file: %v", err)
		}
		directives, err := parseConfiguration(content)
		if err != nil {
			t.Fatalf("generated file: %v", err)
		}
		for host, want := range map[string]bool{"one": true, "two": true, "10.0.0.10": false} {
			lines, _ := section(directives, directive{"Host", []string{host}})
			if got := value(lines, "GlobalKnownHostsFile") != "none"; got != want {
				t.Errorf("trust sources of %s: got %t, want %t", host, got, want)
			}
		}
	})

	t.Run("second_jump_server", func(t *testing.T) {
		f := newFake(t, behaviour{}, Settings{}, twoJumps())
		program := filepath.Join(f.runtime.Path(), "no-program")
		f.behave(behaviour{Attempts: []attempt{{JumpLog: passedOne, Log: fetchLog(program, "one_22__two_22", key), Status: 255}}})
		offer, err := f.dialer.FetchHopKeys(context.Background(), Target{Server: "web1"}, 1)
		if err != nil || offer.Hop != 1 || !slices.Equal(offer.Keys, []HostKey{key}) {
			t.Fatalf("FetchHopKeys: got %+v and the error %v, want the key of the hop 1", offer, err)
		}
		started := f.fetching()[0].Args
		if got := started[len(started)-1]; got != "two" {
			t.Errorf("destination: got %q, want the second jump server", got)
		}
	})

	for _, test := range []struct {
		name, jumps, own string
		want             exit.Code
		wantHop          string
	}{
		{name: "earlier_hop_unknown", jumps: startedTwoLog + passedOne + reachedTwo + "No ED25519 host key is known for one_22__two_22 and you have requested strict checking.\r\nHost key verification failed.\r\n", own: closedEcho, want: exit.SSHHostKeyUnknown, wantHop: "hop 2 of 3"},
		{name: "earlier_hop_refuses_the_key", jumps: startedTwoLog + reachedOne + "ops@one: Permission denied (publickey).\r\n" + closedEcho, own: closedEcho, want: exit.SSHAuthentication, wantHop: "hop 1 of 3"},
		{name: "server_not_reached", jumps: fetchJumpLog + "channel 0: open failed: connect failed: No route to host\r\nstdio forwarding failed\r\n", own: closedEcho, want: exit.SSHUnreachable, wantHop: "hop 3 of 3"},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newFake(t, behaviour{Attempts: []attempt{{JumpLog: test.jumps, Log: test.own, Status: 255}}}, Settings{}, twoJumps())
			offer, err := f.dialer.FetchHopKeys(context.Background(), Target{Server: "web1"}, 2)
			e := structured(t, err)
			if e.Code != test.want || !strings.Contains(e.Cause, test.wantHop) || len(offer.Keys) != 0 {
				t.Errorf("FetchHopKeys: got %+v, the code %s and the cause %q, want no key, %s and %q", offer, e.Code, e.Cause, test.want, test.wantHop)
			}
		})
	}

	t.Run("position_outside_the_route", func(t *testing.T) {
		f := newFake(t, behaviour{}, Settings{}, twoJumps())
		for _, index := range []int{-1, 3} {
			if _, err := f.dialer.FetchHopKeys(context.Background(), Target{Server: "web1"}, index); err == nil {
				t.Errorf("FetchHopKeys of the hop %d: got no error, want one", index)
			}
			if _, err := f.dialer.RecordedKeys(context.Background(), HostKeyOffer{Server: "web1", Hop: index, Name: name, Keys: []HostKey{key}}); err == nil {
				t.Errorf("RecordedKeys of the hop %d: got no error, want one", index)
			}
		}
		if got := len(f.fetching()); got != 0 {
			t.Errorf("starts of the client: got %d, want none", got)
		}
	})
}
