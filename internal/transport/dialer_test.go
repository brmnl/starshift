package transport

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/exit"
)

// The texts that the client writes to its log, as OpenSSH 10.2 wrote them.
const (
	establishedLog = "debug1: Connecting to 203.0.113.10 [203.0.113.10] port 22.\r\ndebug1: Connection established.\r\n"
	deniedLog      = "deploy@203.0.113.10: Permission denied (publickey).\r\n"
)

// fake is a dialer whose client is the stand-in. It opens no connection.
type fake struct {
	t *testing.T
	// directory holds the stand-in and its records.
	directory string
	dialer    *Dialer
	runtime   *RuntimeDir
	// project is the project root of the test. It is empty for a fake
	// without a project.
	project string
	// system is the folder of the system-wide known hosts files of the
	// test, which do not exist.
	system string

	mu      sync.Mutex
	retries []Retry
	waits   []time.Duration
	masters []int
}

// exampleServers returns n servers with the names web1, web2 and so on.
func exampleServers(n int) []Server {
	servers := make([]Server, 0, n)
	for i := range n {
		servers = append(servers, Server{Name: "web" + strconv.Itoa(i+1), Host: "203.0.113." + strconv.Itoa(i+10), User: "deploy"})
	}
	return servers
}

// sources states the trust sources of a fake.
type sources struct {
	// noProject leaves the fake without a project.
	noProject bool
	// knownHosts is the value of the variable STARSHIFT_KNOWN_HOSTS.
	knownHosts string
	// home is the home directory of the account, for an identity file
	// whose path begins with "~/". It is a folder of the test.
	home string
}

// newFake creates a dialer with the stand-in as its client. The waits
// before retries are recorded and not waited for, and their random
// factor is 1. The dialer is closed with the test, and the test fails
// when a master that it started still runs afterwards or the runtime
// directory still exists. Its trust sources are a project in a folder of
// the test, without a project file, unless the test states others.
func newFake(t *testing.T, b behaviour, settings Settings, servers []Server, given ...sources) *fake {
	t.Helper()
	var trusted sources
	if len(given) > 0 {
		trusted = given[0]
	}
	if b.Output == "" {
		b.Output = "OpenSSH_9.9p1\n"
	}
	directory := installStandIn(t, b)
	env := environment(t, map[string]string{
		"PATH":          directory,
		"HOME":          "/home/operator",
		"USER":          "operator",
		"LOGNAME":       "operator",
		"SSH_AUTH_SOCK": "/run/user/1000/agent.sock",
		"TERM":          "xterm-256color",
		"LANG":          "de_DE.UTF-8",
		"API_TOKEN":     "s3cret",
	})
	client, err := FindClient(context.Background(), env)
	if err != nil {
		t.Fatalf("FindClient: got the error %v, want none", err)
	}
	if settings.Profile == 0 {
		settings.Profile = ProfileIsolated
	}
	configuration, err := NewConfiguration(settings, servers)
	if err != nil {
		t.Fatalf("NewConfiguration: got the error %v, want none", err)
	}
	runtime, err := NewRuntimeDir(env)
	if err != nil {
		t.Fatalf("NewRuntimeDir: got the error %v, want none", err)
	}
	file, err := configuration.Write(runtime)
	if err != nil {
		t.Fatalf("Write: got the error %v, want none", err)
	}
	f := &fake{t: t, directory: directory, runtime: runtime}
	var project *ProjectTrust
	if !trusted.noProject {
		f.project = t.TempDir()
		if project, err = NewProjectTrust(f.project); err != nil {
			t.Fatalf("NewProjectTrust: got the error %v, want none", err)
		}
	}
	system := systemFiles(t)
	f.system = filepath.Dir(system[0])
	trust, err := NewTrust(project, trusted.knownHosts, system, runtime)
	if err != nil {
		t.Fatalf("NewTrust: got the error %v, want none", err)
	}
	dialer, err := NewDialer(DialerOptions{
		Client:        client,
		Environment:   env,
		Configuration: configuration,
		File:          file,
		RuntimeDir:    runtime,
		Home:          trusted.home,
		Trust:         trust,
		OnRetry: func(r Retry) {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.retries = append(f.retries, r)
		},
	})
	if err != nil {
		t.Fatalf("NewDialer: got the error %v, want none", err)
	}
	dialer.sleep = func(_ context.Context, wait time.Duration) error {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.waits = append(f.waits, wait)
		return nil
	}
	dialer.factor = func() float64 { return 1 }
	f.dialer = dialer
	t.Cleanup(func() {
		if err := dialer.Close(context.Background()); err != nil {
			t.Errorf("Close of the dialer: got the error %v, want none", err)
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		for _, pid := range f.masters {
			if !processGone(pid) {
				t.Errorf("master process %d: got a running process after Close, want none", pid)
			}
		}
		if exists(t, runtime.Path()) {
			t.Errorf("runtime directory %s: got a directory after Close, want none", runtime.Path())
		}
	})
	return f
}

// behave replaces the behaviour of the stand-in.
func (f *fake) behave(b behaviour) {
	f.t.Helper()
	if err := os.Remove(filepath.Join(f.directory, clientProgram)); err != nil {
		f.t.Fatalf("removing the stand-in: %v", err)
	}
	installStandInAt(f.t, f.directory, b)
}

// connect opens the connection to a server and notes its master, which
// must be gone when the test ends.
func (f *fake) connect(server string) *Connection {
	f.t.Helper()
	connection, err := f.dialer.Connect(context.Background(), Target{Server: server})
	if err != nil {
		f.t.Fatalf("Connect to %s: got the error %v, want none", server, err)
	}
	f.note(connection)
	return connection
}

func (f *fake) note(connection *Connection) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.masters = append(f.masters, connection.pid)
}

// opening returns the starts of the stand-in that opened a connection or
// tried to.
func (f *fake) opening() []record {
	f.t.Helper()
	var records []record
	for _, r := range starts(f.t, f.directory) {
		if argumentAfter(r.Args, "-F") != "none" && argumentAfter(r.Args, "-E") != "" && strings.Contains(strings.Join(r.Args, " "), "ControlMaster=yes") {
			records = append(records, r)
		}
	}
	return records
}

// highest returns the largest number of starts that were opening a
// connection at the same moment.
func (f *fake) highest() int {
	f.t.Helper()
	data, err := fs.ReadFile(os.DirFS(f.directory), activeFile)
	if err != nil {
		f.t.Fatalf("reading the numbers of the stand-in: %v", err)
	}
	highest := 0
	for line := range strings.Lines(string(data)) {
		n, err := strconv.Atoi(strings.TrimSpace(line))
		if err != nil {
			f.t.Fatalf("number of the stand-in: got %q", line)
		}
		highest = max(highest, n)
	}
	return highest
}

// Spec: HST-039, CLI-009
func TestNewConfiguration_Limits(t *testing.T) {
	tests := []struct {
		name     string
		settings Settings
		option   string
	}{
		{name: "default", settings: Settings{}},
		{name: "one_connection_at_a_time", settings: Settings{ConnectParallel: 1}},
		{name: "upper_bound", settings: Settings{ConnectParallel: 64}},
		{name: "limit_of_the_invocation", settings: Settings{Timeout: 10 * time.Minute}},
		{name: "above_the_range", settings: Settings{ConnectParallel: 65}, option: "--connect-parallel"},
		{name: "negative_number", settings: Settings{ConnectParallel: -1}, option: "--connect-parallel"},
		{name: "negative_limit_of_the_invocation", settings: Settings{Timeout: -time.Second}, option: "--timeout"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			test.settings.Profile = ProfileIsolated
			_, err := NewConfiguration(test.settings, nil)
			if test.option == "" {
				if err != nil {
					t.Errorf("NewConfiguration: got the error %v, want none", err)
				}
				return
			}
			e := structured(t, err)
			if e.Class != exit.Usage || e.Code != exit.UsageInvalidValue || !strings.Contains(e.Message, test.option) {
				t.Errorf("error: got %+v, want a usage error that names %s", e, test.option)
			}
		})
	}
	if got := (Settings{}).connectParallel(); got != 8 {
		t.Errorf("connections established at the same time without the option: got %d, want 8", got)
	}
}

func TestNewDialer_Refused(t *testing.T) {
	f := newFake(t, behaviour{}, Settings{}, exampleServers(1))
	valid := DialerOptions{
		Client:        f.dialer.client,
		Configuration: f.dialer.configuration,
		File:          f.dialer.file,
		RuntimeDir:    f.runtime,
		Trust:         f.dialer.trust,
	}
	other, err := NewRuntimeDir(f.dialer.environment)
	if err != nil {
		t.Fatalf("NewRuntimeDir: got the error %v, want none", err)
	}
	t.Cleanup(func() {
		if err := other.Remove(); err != nil {
			t.Errorf("Remove: got the error %v, want none", err)
		}
	})
	elsewhere, err := NewTrust(nil, "", systemFiles(t), other)
	if err != nil {
		t.Fatalf("NewTrust: got the error %v, want none", err)
	}
	tests := []struct {
		name   string
		change func(*DialerOptions)
	}{
		{name: "no_client", change: func(o *DialerOptions) { o.Client = Client{} }},
		{name: "no_configuration", change: func(o *DialerOptions) { o.Configuration = nil }},
		{name: "no_runtime_directory", change: func(o *DialerOptions) { o.RuntimeDir = nil }},
		{name: "file_outside_the_runtime_directory", change: func(o *DialerOptions) { o.File = "/etc/ssh/ssh_config" }},
		{name: "no_trust_sources", change: func(o *DialerOptions) { o.Trust = nil }},
		{name: "trust_sources_of_another_runtime_directory", change: func(o *DialerOptions) { o.Trust = elsewhere }},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			options := valid
			test.change(&options)
			if dialer, err := NewDialer(options); err == nil || dialer != nil {
				t.Errorf("NewDialer: got %v and the error %v, want no dialer and an error", dialer, err)
			}
		})
	}
}

// Spec: HST-040
func TestRetryWait(t *testing.T) {
	tests := []struct {
		retry  int
		factor float64
		want   time.Duration
	}{
		{retry: 1, factor: 1, want: 2 * time.Second},
		{retry: 2, factor: 1, want: 4 * time.Second},
		{retry: 3, factor: 1, want: 8 * time.Second},
		{retry: 1, factor: 0.5, want: time.Second},
		{retry: 1, factor: 1.5, want: 3 * time.Second},
		{retry: 3, factor: 0.5, want: 4 * time.Second},
		{retry: 3, factor: 1.5, want: 12 * time.Second},
	}
	for _, test := range tests {
		t.Run(strconv.Itoa(test.retry)+"_"+strconv.FormatFloat(test.factor, 'f', 1, 64), func(t *testing.T) {
			if got := retryWait(test.retry, test.factor); got != test.want {
				t.Errorf("wait before retry %d with the factor %.1f: got %s, want %s", test.retry, test.factor, got, test.want)
			}
		})
	}
	for range 1000 {
		if got := randomFactor(); got < 0.5 || got > 1.5 {
			t.Fatalf("random factor: got %v, want a number from 0.5 to 1.5", got)
		}
	}
}

// Spec: HST-040
func TestNewDialer_Sleep(t *testing.T) {
	f := newFake(t, behaviour{Attempts: []attempt{{Log: refusedLog, Status: 255}}}, Settings{}, exampleServers(1))
	// A dialer with the parts of the fake and with a wait that the caller
	// gives: the waits before the retries pass through it, and none passes
	// on the clock.
	var waits []time.Duration
	dialer, err := NewDialer(DialerOptions{
		Client:        f.dialer.client,
		Environment:   f.dialer.environment,
		Configuration: f.dialer.configuration,
		File:          f.dialer.file,
		RuntimeDir:    f.runtime,
		Trust:         f.dialer.trust,
		Sleep: func(_ context.Context, wait time.Duration) error {
			waits = append(waits, wait)
			return nil
		},
	})
	if err != nil {
		t.Fatalf("NewDialer: got the error %v, want none", err)
	}
	started := time.Now()
	_, err = dialer.Connect(context.Background(), Target{Server: "web1"})
	if code(err) != exit.SSHRefused {
		t.Errorf("Connect: got the error %v, want %s", err, exit.SSHRefused)
	}
	if len(waits) != maxRetries {
		t.Fatalf("waits: got %v, want one before each of the %d retries", waits, maxRetries)
	}
	for i, wait := range waits {
		base := retryBase << i
		if wait < base/2 || wait > base+base/2 {
			t.Errorf("wait before retry %d: got %s, want %s multiplied by a factor from 0.5 to 1.5", i+1, wait, base)
		}
	}
	if elapsed := time.Since(started); elapsed > 10*time.Second {
		t.Errorf("Connect: got the result after %s, want it without a wait on the clock", elapsed.Round(time.Millisecond))
	}
	if err := dialer.Close(context.Background()); err != nil {
		t.Errorf("Close: got the error %v, want none", err)
	}
}

// Spec: HST-040
func TestConnect_Retry(t *testing.T) {
	refused := attempt{Log: refusedLog, Status: 255}
	tests := []struct {
		name     string
		attempts []attempt
		// want is the code of the error, or empty for a connection.
		want         exit.Code
		wantAttempts int
		wantReason   string
	}{
		{
			name:         "accepted_at_once",
			wantAttempts: 1,
		},
		{
			name:         "refused_twice_then_accepted",
			attempts:     []attempt{refused, refused, {}},
			wantAttempts: 3,
			wantReason:   "connection refused",
		},
		{
			name:         "refused_three_times_then_accepted",
			attempts:     []attempt{refused, refused, refused, {}},
			wantAttempts: 4,
			wantReason:   "connection refused",
		},
		{
			name:         "refused_every_time",
			attempts:     []attempt{refused},
			want:         exit.SSHRefused,
			wantAttempts: 4,
			wantReason:   "connection refused",
		},
		{
			name:         "timed_out_every_time",
			attempts:     []attempt{{Log: "ssh: connect to host 203.0.113.10 port 22: Connection timed out\r\n", Status: 255}},
			want:         exit.SSHTimeout,
			wantAttempts: 4,
			wantReason:   "connection timed out",
		},
		{
			name:         "name_resolution_fails_temporarily",
			attempts:     []attempt{{Log: "ssh: Could not resolve hostname web1.example.com: Temporary failure in name resolution\r\n", Status: 255}},
			want:         exit.SSHNameTemporary,
			wantAttempts: 4,
			wantReason:   "temporary failure of name resolution",
		},
		{
			name:         "closed_before_the_identification",
			attempts:     []attempt{{Log: establishedLog + "Connection closed by 203.0.113.10 port 22\r\n", Status: 255}},
			want:         exit.SSHClosedEarly,
			wantAttempts: 4,
			wantReason:   "connection closed before the SSH identification exchange completed",
		},
		{
			name:         "name_does_not_exist",
			attempts:     []attempt{{Log: "ssh: Could not resolve hostname web1.example.com: Name or service not known\r\n", Status: 255}},
			want:         exit.SSHNameUnresolved,
			wantAttempts: 1,
		},
		{
			name:         "network_unreachable",
			attempts:     []attempt{{Log: "ssh: connect to host 2001:db8::20 port 22: Network is unreachable\r\n", Status: 255}},
			want:         exit.SSHUnreachable,
			wantAttempts: 1,
		},
		{
			name:         "key_rejected",
			attempts:     []attempt{{Log: establishedLog + deniedLog, Status: 255}},
			want:         exit.SSHAuthentication,
			wantAttempts: 1,
		},
		{
			name:         "host_key_changed",
			attempts:     []attempt{{Log: "Host key for 203.0.113.10 has changed and you have requested strict checking.\r\nHost key verification failed.\r\n", Status: 255}},
			want:         exit.SSHHostKeyChanged,
			wantAttempts: 1,
		},
		{
			name:         "refused_then_key_rejected",
			attempts:     []attempt{refused, {Log: deniedLog, Status: 255}},
			want:         exit.SSHAuthentication,
			wantAttempts: 2,
			wantReason:   "connection refused",
		},
		{
			name:         "failure_that_is_not_recognised",
			attempts:     []attempt{{Log: "something that no version of the client has printed so far\r\n", Status: 255}},
			want:         exit.SSHUnclassified,
			wantAttempts: 1,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			f := newFake(t, behaviour{Attempts: test.attempts}, Settings{}, exampleServers(1))
			results := f.dialer.ConnectAll(context.Background(), []Target{{Server: "web1"}})
			result := results[0]
			if result.Connection != nil {
				f.note(result.Connection)
			}
			if result.Attempts != test.wantAttempts || len(f.opening()) != test.wantAttempts {
				t.Errorf("attempts: got %d reported and %d starts of the client, want %d", result.Attempts, len(f.opening()), test.wantAttempts)
			}
			if test.want == "" {
				if result.Err != nil || result.Connection == nil {
					t.Fatalf("result: got the error %v, want a connection", result.Err)
				}
			} else {
				e := structured(t, result.Err)
				if e.Code != test.want || e.Class != exit.Refused || e.Scope.Server != "web1" || result.Connection != nil {
					t.Errorf("error: got the code %s, the class %d and the server %q, want %s, %d and web1, and no connection", e.Code, e.Class, e.Scope.Server, test.want, exit.Refused)
				}
				if test.want == exit.SSHUnclassified && !strings.Contains(e.Cause, "something that no version of the client has printed so far") {
					t.Errorf("cause: got %q, want the text that the client printed", e.Cause)
				}
			}
			f.mu.Lock()
			defer f.mu.Unlock()
			// Every attempt but the last was followed by a retry.
			wantRetries := 0
			if test.wantReason != "" {
				wantRetries = test.wantAttempts - 1
			}
			if len(f.retries) != wantRetries || len(f.waits) != wantRetries {
				t.Fatalf("retries: got %d retries and %d waits, want %d", len(f.retries), len(f.waits), wantRetries)
			}
			for i, retry := range f.retries {
				want := Retry{Server: "web1", Hop: "web1", Attempt: i + 1, Code: retry.Code, Reason: test.wantReason, Wait: 2 * time.Second << i}
				if retry != want || f.waits[i] != want.Wait {
					t.Errorf("retry %d: got %+v after a wait of %s, want %+v", i+1, retry, f.waits[i], want)
				}
			}
		})
	}
}

// Spec: HST-039
func TestConnectAll_Limit(t *testing.T) {
	tests := []struct {
		name     string
		servers  int
		parallel int
		want     int
	}{
		{name: "default", servers: 40, parallel: 0, want: 8},
		{name: "connect_parallel_3", servers: 12, parallel: 3, want: 3},
		{name: "connect_parallel_1", servers: 6, parallel: 1, want: 1},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			servers := test.servers
			f := newFake(t, behaviour{Hold: 100}, Settings{ConnectParallel: test.parallel}, exampleServers(servers))
			targets := make([]Target, 0, servers)
			for _, server := range exampleServers(servers) {
				targets = append(targets, Target{Server: server.Name})
			}
			results := f.dialer.ConnectAll(context.Background(), targets)
			if len(results) != servers {
				t.Fatalf("results: got %d, want %d", len(results), servers)
			}
			for i, result := range results {
				if result.Err != nil || result.Connection == nil || result.Server != targets[i].Server {
					t.Fatalf("result %d: got the server %s and the error %v, want a connection to %s", i+1, result.Server, result.Err, targets[i].Server)
				}
				f.note(result.Connection)
			}
			if got := f.highest(); got > test.want || (test.want > 1 && got < 2) {
				t.Errorf("connections established at the same time: got at most %d, want at most %d and more than 1", got, test.want)
			}
		})
	}
}

// Spec: HST-039
func TestConnectAll_LimitOfAFirstJumpServer(t *testing.T) {
	jump := func(int) []Hop { return []Hop{{Host: "one", User: "ops"}} }
	tests := []struct {
		name     string
		parallel int
		// route returns the jump servers of a server.
		route    func(server int) []Hop
		min, max int
	}{
		// Case HST-039-2.
		{name: "one_first_jump_server", route: jump, min: 2, max: 4},
		{name: "lower_connect_parallel", parallel: 2, route: jump, min: 2, max: 2},
		{name: "higher_connect_parallel", parallel: 12, route: jump, min: 2, max: 4},
		{
			// One jump server, written in two ways and followed by another.
			name: "one_first_jump_server_in_several_routes",
			route: func(server int) []Hop {
				return [][]Hop{{{Host: "one", User: "ops"}}, {{Host: "ONE", User: "ops", Port: 22}}, {{Host: "one", User: "ops"}, {Host: "two", User: "ops"}}}[server%3]
			},
			min: 2, max: 4,
		},
		{
			// Two jump servers have their own places, and the limit for all
			// servers holds beside them.
			name: "two_first_jump_servers",
			route: func(server int) []Hop {
				return []Hop{{Host: []string{"one", "two"}[server%2], User: "ops"}}
			},
			min: 5, max: 8,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			servers := exampleServers(12)
			targets := make([]Target, 0, len(servers))
			for i := range servers {
				servers[i].Jump = test.route(i)
				targets = append(targets, Target{Server: servers[i].Name})
			}
			f := newFake(t, behaviour{Hold: 400}, Settings{ConnectParallel: test.parallel}, servers)
			for i, result := range f.dialer.ConnectAll(context.Background(), targets) {
				if result.Err != nil {
					t.Fatalf("result %d: got the error %v, want a connection", i+1, result.Err)
				}
				f.note(result.Connection)
			}
			if got := f.highest(); got < test.min || got > test.max {
				t.Errorf("connections established at the same time: got at most %d, want %d to %d", got, test.min, test.max)
			}
		})
	}

	t.Run("end_while_waiting", func(t *testing.T) {
		server := twoJumps()[0]
		f := newFake(t, behaviour{}, Settings{ConnectParallel: 1}, []Server{server})
		leave, entered := f.dialer.enterEstablishment(context.Background(), server)
		if !entered {
			t.Fatal("first place: got none, want one")
		}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		result := f.dialer.ConnectAll(ctx, []Target{{Server: server.Name}})[0]
		if result.Err == nil || result.Attempts != 0 {
			t.Errorf("result: got the error %v after %d attempts, want an error after none", result.Err, result.Attempts)
		}
		leave()
		f.connect(server.Name)
	})
}

// Spec: HST-042
func TestConnectAll_OneResultPerServer(t *testing.T) {
	servers := exampleServers(5)
	f := newFake(t, behaviour{Unreachable: []string{servers[1].Host, servers[4].Host}}, Settings{}, servers)
	targets := make([]Target, 0, len(servers))
	for _, server := range servers {
		targets = append(targets, Target{Server: server.Name})
	}
	results := f.dialer.ConnectAll(context.Background(), targets)
	if len(results) != len(servers) {
		t.Fatalf("results: got %d, want one for each of the %d servers", len(results), len(servers))
	}
	for i, result := range results {
		if result.Server != servers[i].Name {
			t.Errorf("result %d: got the server %s, want %s, the order of the targets", i+1, result.Server, servers[i].Name)
		}
		if result.Connection != nil {
			f.note(result.Connection)
		}
		if i == 1 || i == 4 {
			e := structured(t, result.Err)
			if e.Code != exit.SSHRefused || e.Scope.Server != servers[i].Name || result.Connection != nil || result.Attempts != 4 {
				t.Errorf("%s: got the code %s for the server %q after %d attempts, want %s for %s after 4", servers[i].Name, e.Code, e.Scope.Server, result.Attempts, exit.SSHRefused, servers[i].Name)
			}
			continue
		}
		if result.Err != nil || result.Connection == nil || result.Attempts != 1 {
			t.Errorf("%s: got the error %v after %d attempts, want a connection after 1", servers[i].Name, result.Err, result.Attempts)
		}
	}

	t.Run("unknown_server", func(t *testing.T) {
		results := f.dialer.ConnectAll(context.Background(), []Target{{Server: "db1"}})
		if results[0].Err == nil || results[0].Connection != nil || results[0].Attempts != 0 {
			t.Errorf("result: got %+v, want an error and no attempt", results[0])
		}
	})
	t.Run("server_that_has_its_connection", func(t *testing.T) {
		connection, err := f.dialer.Connect(context.Background(), Target{Server: "web1"})
		if err == nil {
			f.note(connection)
			t.Errorf("second Connect: got a connection, want an error, because a server has one shared connection")
		}
	})
}

// Spec: HST-042
func TestConnectAll_Interrupted(t *testing.T) {
	const servers = 6
	f := newFake(t, behaviour{Hold: 300}, Settings{ConnectParallel: 1}, exampleServers(servers))
	targets := make([]Target, 0, servers)
	for _, server := range exampleServers(servers) {
		targets = append(targets, Target{Server: server.Name})
	}
	// The interrupt arrives while the second server is being connected
	// to: one connection is established at a time, so the second start of
	// the client shows that the first server is connected.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var watcher sync.WaitGroup
	watcher.Go(func() {
		for ctx.Err() == nil {
			data, err := fs.ReadFile(os.DirFS(f.directory), startsFile)
			if err == nil && strings.Count(string(data), "ControlMaster=yes") >= 2 {
				cancel()
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	})
	results := f.dialer.ConnectAll(ctx, targets)
	cancel()
	watcher.Wait()
	if len(results) != servers {
		t.Fatalf("results: got %d, want one for each of the %d servers", len(results), servers)
	}
	connected, notStarted := 0, 0
	for _, result := range results {
		switch {
		case result.Connection != nil:
			f.note(result.Connection)
			connected++
		case result.Attempts == 0:
			notStarted++
			if !errors.Is(result.Err, context.Canceled) {
				t.Errorf("%s: got the error %v, want one that wraps context.Canceled as the reason why nothing was started", result.Server, result.Err)
			}
		default:
			if !errors.Is(result.Err, context.Canceled) {
				t.Errorf("%s: got the error %v, want one that wraps context.Canceled", result.Server, result.Err)
			}
		}
	}
	if connected < 1 || notStarted < 3 {
		t.Errorf("results: got %d connected and %d not started, want 1 or more connected and 3 or more not started", connected, notStarted)
	}
	if got := len(f.opening()); got > servers-notStarted {
		t.Errorf("starts of the client: got %d, want none after the interrupt", got)
	}

	// After the interrupt the dialer closes its connections and removes
	// the runtime directory, also with a context that has ended.
	if err := f.dialer.Close(ctx); err != nil {
		t.Errorf("Close: got the error %v, want none", err)
	}
	if exists(t, f.runtime.Path()) {
		t.Errorf("runtime directory: got one after Close, want none")
	}
	if _, err := f.dialer.Connect(context.Background(), Target{Server: "web1"}); !errors.Is(err, ErrDialerClosed) {
		t.Errorf("Connect after Close: got %v, want ErrDialerClosed", err)
	}
}

// Spec: HST-038, CLI-009
func TestConnect_Deadlines(t *testing.T) {
	t.Run("authentication_limit_counts_from_the_established_connection", func(t *testing.T) {
		f := newFake(t, behaviour{Attempts: []attempt{{Log: establishedLog, Hang: true}}}, Settings{ConnectTimeout: 2 * time.Minute}, exampleServers(1))
		f.dialer.authentication = 300 * time.Millisecond
		begin := time.Now()
		_, err := f.dialer.Connect(context.Background(), Target{Server: "web1"})
		elapsed := time.Since(begin)
		e := structured(t, err)
		if e.Code != exit.SSHTimeout || e.Class != exit.Refused || !strings.Contains(e.Cause, "authentication") || !strings.Contains(e.Cause, "300ms") {
			t.Errorf("error: got the code %s and the cause %q, want %s and the time limit of the authentication, 300ms", e.Code, e.Cause, exit.SSHTimeout)
		}
		if elapsed < 300*time.Millisecond || elapsed > 20*time.Second {
			t.Errorf("end of the attempt: got %s, want about 300ms", elapsed.Round(time.Millisecond))
		}
		if got := len(f.opening()); got != 1 {
			t.Errorf("attempts: got %d, want 1, because the failure is not retried", got)
		}
	})
	t.Run("time_before_the_connection_is_established_does_not_count", func(t *testing.T) {
		// The hop accepts the connection late: the client reports no
		// established connection. The time limit of the authentication,
		// 300ms, does not end the attempt; the attempt ends when the time
		// for the connection, 1s, and that limit have both passed.
		f := newFake(t, behaviour{Attempts: []attempt{{Log: "debug1: Connecting to 203.0.113.10 [203.0.113.10] port 22.\r\n", Hang: true}}}, Settings{ConnectTimeout: time.Second}, exampleServers(1))
		f.dialer.authentication = 300 * time.Millisecond
		begin := time.Now()
		_, err := f.dialer.Connect(context.Background(), Target{Server: "web1"})
		elapsed := time.Since(begin)
		e := structured(t, err)
		if e.Code != exit.SSHTimeout || !strings.Contains(e.Cause, "1s300ms") {
			t.Errorf("error: got the code %s and the cause %q, want %s and the time limit of the attempt, 1s300ms", e.Code, e.Cause, exit.SSHTimeout)
		}
		if elapsed < 1300*time.Millisecond || elapsed > 20*time.Second {
			t.Errorf("end of the attempt: got %s, want about 1.3s and not 300ms", elapsed.Round(time.Millisecond))
		}
	})
	t.Run("limit_of_the_invocation", func(t *testing.T) {
		f := newFake(t, behaviour{Attempts: []attempt{{Hang: true}}}, Settings{Timeout: 10 * time.Minute}, exampleServers(2))
		ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
		defer cancel()
		results := f.dialer.ConnectAll(ctx, []Target{{Server: "web1"}, {Server: "web2"}})
		for _, result := range results {
			e := structured(t, result.Err)
			if e.Code != exit.TimeoutInvocation || e.Class != exit.Failed || e.Scope.Server != result.Server {
				t.Errorf("%s: got the code %s, the class %d and the server %q, want %s, %d and the server", result.Server, e.Code, e.Class, e.Scope.Server, exit.TimeoutInvocation, exit.Failed)
			}
			if text := e.Message + " " + e.Cause; !strings.Contains(text, "--timeout") || !strings.Contains(text, "10m") || !strings.Contains(text, result.Server) {
				t.Errorf("%s: got %q, want the option --timeout, its value 10m and the step in progress", result.Server, text)
			}
		}
	})
	t.Run("deadline_of_the_caller_without_a_limit_of_the_invocation", func(t *testing.T) {
		f := newFake(t, behaviour{Attempts: []attempt{{Hang: true}}}, Settings{}, exampleServers(1))
		ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
		defer cancel()
		_, err := f.dialer.Connect(ctx, Target{Server: "web1"})
		if !errors.Is(err, context.DeadlineExceeded) || code(err) != "" {
			t.Errorf("error: got %v, want one that wraps context.DeadlineExceeded and has no code", err)
		}
	})
	t.Run("retry_wait_ended_by_the_caller", func(t *testing.T) {
		f := newFake(t, behaviour{Attempts: []attempt{{Log: refusedLog, Status: 255}}}, Settings{}, exampleServers(1))
		f.dialer.sleep = sleep
		ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
		defer cancel()
		results := f.dialer.ConnectAll(ctx, []Target{{Server: "web1"}})
		if !errors.Is(results[0].Err, context.DeadlineExceeded) || results[0].Attempts != 1 {
			t.Errorf("result: got the error %v after %d attempts, want one that wraps context.DeadlineExceeded after 1", results[0].Err, results[0].Attempts)
		}
	})
}

// Spec: HST-042
func TestDialer_CloseWhileConnecting(t *testing.T) {
	tests := []struct {
		name      string
		behaviour behaviour
	}{
		{name: "client_that_is_connecting", behaviour: behaviour{Attempts: []attempt{{Hang: true}}}},
		{name: "wait_before_a_retry", behaviour: behaviour{Attempts: []attempt{{Log: refusedLog, Status: 255}}}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			f := newFake(t, test.behaviour, Settings{}, exampleServers(1))
			// The wait before a retry lasts until its context ends.
			f.dialer.sleep = func(ctx context.Context, _ time.Duration) error {
				<-ctx.Done()
				return ctx.Err()
			}
			results := make(chan ConnectResult, 1)
			go func() {
				results <- f.dialer.ConnectAll(context.Background(), []Target{{Server: "web1"}})[0]
			}()
			// The client was started for the first attempt.
			deadline := time.Now().Add(10 * time.Second)
			for len(f.opening()) == 0 {
				if time.Now().After(deadline) {
					t.Fatalf("starts of the client: got none within 10s, want one")
				}
				time.Sleep(10 * time.Millisecond)
			}
			begin := time.Now()
			if err := f.dialer.Close(context.Background()); err != nil {
				t.Errorf("Close: got the error %v, want none", err)
			}
			select {
			case result := <-results:
				if !errors.Is(result.Err, ErrDialerClosed) || result.Connection != nil {
					t.Errorf("result: got the error %v, want ErrDialerClosed and no connection", result.Err)
				}
			case <-time.After(10 * time.Second):
				t.Fatalf("ConnectAll: got no result within 10s of Close, want the establishment given up")
			}
			if elapsed := time.Since(begin); elapsed > 10*time.Second {
				t.Errorf("Close: got %s, want an end at once", elapsed.Round(time.Millisecond))
			}
			if exists(t, f.runtime.Path()) {
				t.Errorf("runtime directory: got one after Close, want none")
			}
		})
	}
}

// code returns the code of a structured error, or the empty code.
func code(err error) exit.Code {
	var e *exit.StructuredError
	if errors.As(err, &e) {
		return e.Code
	}
	return ""
}

// generatedFile returns the file that an argument list names with -F. It
// is the generated file of a server of the configuration, in the runtime
// directory of the fake: every server has a file of its own.
func generatedFile(t *testing.T, f *fake, arguments []string) string {
	t.Helper()
	file := argumentAfter(arguments, "-F")
	for _, server := range f.dialer.configuration.Servers() {
		if file == FileOf(filepath.Join(f.runtime.Path(), configurationName), server) {
			return file
		}
	}
	t.Errorf("file of the arguments: got %q, want the generated file of a server in the runtime directory", file)
	return file
}
