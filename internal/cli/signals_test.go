package cli

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/output"
)

// The tests of this file send signals to invocations through the channel
// of the invocation, at moments that the invocation reaches by itself: no
// test waits for a time to pass, and no test sends a signal to a process.
// The stand-in for the client is a process of its own. After every run
// the site holds no runtime directory, and no stand-in still runs.

// signalLine is the line that states the first signal.
func signalLine(name string) string {
	return name + " received: stopping in an orderly way; a second signal ends starshift at once\n"
}

// signalCase is one invocation that receives signals, on a site of its
// own.
type signalCase struct {
	name string
	// configuration is the configuration file, inventoryConfiguration
	// when it is empty, and recorded the content of the project file.
	configuration string
	recorded      string
	hosts         map[string]standInHost
	// lockHeld makes another invocation hold the lock of the project file.
	lockHeld bool
	in       invocation
	// wantClass is the exit class, and wantCode the code of the error
	// with which the run ends, empty for a run without an error.
	wantClass exit.Class
	wantCode  exit.Code
	// wantFile is the content of the project file after the run. Without
	// it the project has none.
	wantFile string
	// wantContacted holds the addresses of the servers that were
	// contacted.
	wantContacted []string
	// wantOutcomes holds the outcome of every server in the document of a
	// run with JSON output, in the order of the inventory.
	wantOutcomes []string
	wantStdout   []string
	wantStderr   []string
}

// run runs the case, with text output and with JSON output, and compares
// the transcript of each run with its golden file.
func (c signalCase) run(t *testing.T, golden goldenFiles) {
	t.Helper()
	for _, form := range []string{outputText, outputJSON} {
		t.Run(form, func(t *testing.T) {
			configuration := c.configuration
			if configuration == "" {
				configuration = inventoryConfiguration
			}
			files := map[string]string{"starshift.yaml": configuration}
			if c.recorded != "" {
				files[".starshift/known_hosts"] = c.recorded
			}
			s := newSite(t, files, c.hosts)
			if c.lockHeld {
				defer holdTrustLock(t, s)()
			}
			in := c.in
			in.env = isolated()
			if form == outputJSON {
				in.args = slices.Concat(in.args, []string{"--output", "json"})
			}
			got := s.run(in)
			golden.check(t, c.name+"_"+form+".golden", s.transcript(in, got))

			if got.class != c.wantClass || codeOf(got.err) != string(c.wantCode) {
				t.Errorf("run: got the exit class %d and the code %q, want %d and %q\nstandard error: %s", got.class, codeOf(got.err), c.wantClass, c.wantCode, got.stderr)
			}
			if content, _ := s.projectFile(); content != c.wantFile {
				t.Errorf("project file after the run: got %q, want %q", content, c.wantFile)
			}
			if contacted := s.contacted(); !slices.Equal(contacted, c.wantContacted) {
				t.Errorf("servers contacted: got %q, want %q", contacted, c.wantContacted)
			}
			if left := s.leftovers(); len(left) != 0 {
				t.Errorf("after the run: got %q, want no runtime directory", left)
			}
			// Nothing of a change of the project file stays behind: the
			// folder holds the project file and the lock file at most.
			names, err := filepath.Glob(filepath.Join(s.project, ".starshift", "*"))
			if err != nil {
				t.Fatalf("list the folder .starshift: got error %v, want none", err)
			}
			for _, name := range names {
				if base := filepath.Base(name); base != "known_hosts" && base != "trust.lock" {
					t.Errorf("folder .starshift after the run: got %s, want the project file and the lock file only", base)
				}
			}
			for _, want := range c.wantStderr {
				if !strings.Contains(got.stderr, want) {
					t.Errorf("standard error:\n got %q\nwant it to contain %q", got.stderr, want)
				}
			}
			if form == outputText {
				for _, want := range c.wantStdout {
					if !strings.Contains(got.stdout, want) {
						t.Errorf("standard output:\n got %q\nwant it to contain %q", got.stdout, want)
					}
				}
				return
			}
			if c.wantOutcomes == nil {
				return
			}
			doc := decode(t, got.stdout)
			var outcomes []string
			servers, _ := doc["servers"].([]any)
			for _, server := range servers {
				entry, _ := server.(map[string]any)
				outcome, _ := entry["outcome"].(string)
				outcomes = append(outcomes, outcome)
			}
			if !slices.Equal(outcomes, c.wantOutcomes) {
				t.Errorf("outcomes of the servers in the document: got %q, want %q", outcomes, c.wantOutcomes)
			}
			if doc["exit_class"] != float64(c.wantClass) {
				t.Errorf("exit class of the document: got %v, want %d", doc["exit_class"], c.wantClass)
			}
			if interrupted := doc["outcome"] == "interrupted"; interrupted != (c.wantCode == exit.InterruptedSignal) {
				t.Errorf("outcome of the document: got %v, want interrupted exactly after a signal that ended work", doc["outcome"])
			}
		})
	}
}

// The first signal begins the orderly end of server trust: no further
// server is started, a server that was not started has the result
// not_started, the work in progress is ended, the runtime directory is
// removed, and the result so far is reported. The exit class is that of
// the signal.
//
// Case HST-042-3, for server trust. Case HST-011-2.
//
// Spec: CLI-032
// Spec: HST-042
// Spec: HST-011
// Spec: CLI-031
func TestSignal_OrderlyEndOfServerTrust(t *testing.T) {
	golden := goldenFolder(t, "signals")
	web1, web2, db1, tools := hostKey(t, 1), hostKey(t, 2), hostKey(t, 3), hostKey(t, 4)
	// web1 is trusted already, and web2 does not answer.
	recorded := knownHostsLine(addressWeb1, web1, "web1")
	hanging := map[string]standInHost{
		addressWeb1:  {Keys: offered(web1)},
		addressWeb2:  {Port: 2222, Hang: true},
		addressDB1:   {Keys: offered(db1)},
		addressTools: {Keys: offered(tools)},
	}
	answering := map[string]standInHost{
		addressWeb1: {Keys: offered(web1)},
		addressWeb2: {Port: 2222, Keys: offered(web2)},
	}
	oneAtATime := []string{"server", "trust", "--accept-new", "--connect-parallel", "1"}
	tests := []signalCase{
		{
			// The signal arrives after the configuration was read and
			// before the client was looked for: no server is contacted,
			// and no runtime directory is created.
			name: "interrupt_before_a_server_is_contacted", hosts: hanging,
			in:        invocation{args: []string{"server", "trust", "--accept-new"}, signals: &signalPlan{at: whenVariableRead, send: []os.Signal{syscall.SIGINT}}},
			wantClass: exit.Interrupted, wantCode: exit.InterruptedSignal,
			wantStderr: []string{signalLine("SIGINT"), "no server was contacted"},
		},
		{
			// One server at a time, in the order of the inventory: web1
			// was settled, the work on web2 is ended, and db1 and tools
			// are not started.
			name: "interrupt_while_servers_are_contacted", recorded: recorded, hosts: hanging,
			in:        invocation{args: oneAtATime, signals: &signalPlan{at: whenClientHangs, send: []os.Signal{syscall.SIGINT}}},
			wantClass: exit.Interrupted, wantCode: exit.InterruptedSignal,
			wantFile: recorded, wantContacted: []string{addressWeb1, addressWeb2},
			wantOutcomes: []string{"succeeded", "failed", "not_started", "not_started"},
			wantStdout: []string{
				"web1: trusted\n", "web2: not trusted (interrupted.signal)\n", "db1: not started (interrupted.signal)\n", "tools: not started (interrupted.signal)\n",
				".starshift/known_hosts trusts 1 of 4 selected servers.\n",
			},
			wantStderr: []string{
				signalLine("SIGINT"),
				"Error: the command was interrupted by SIGINT (interrupted.signal)\n",
				"the signal SIGINT was received while the host keys of the server web2 were being read",
				"the work on the server web2 was ended, and no work was started on the servers db1 and tools; nothing was recorded for these servers, and no server was changed",
			},
		},
		{
			name: "termination_while_servers_are_contacted", recorded: recorded, hosts: hanging,
			in:        invocation{args: oneAtATime, signals: &signalPlan{at: whenClientHangs, send: []os.Signal{syscall.SIGTERM}}},
			wantClass: exit.Terminated, wantCode: exit.InterruptedSignal,
			wantFile: recorded, wantContacted: []string{addressWeb1, addressWeb2},
			wantOutcomes: []string{"succeeded", "failed", "not_started", "not_started"},
			wantStderr:   []string{signalLine("SIGTERM"), "Error: the command was interrupted by SIGTERM (interrupted.signal)\n"},
		},
		{
			// SIGHUP is treated as SIGTERM.
			name: "hangup_while_servers_are_contacted", recorded: recorded, hosts: hanging,
			in:        invocation{args: oneAtATime, signals: &signalPlan{at: whenClientHangs, send: []os.Signal{syscall.SIGHUP}}},
			wantClass: exit.Terminated, wantCode: exit.InterruptedSignal,
			wantFile: recorded, wantContacted: []string{addressWeb1, addressWeb2},
			wantOutcomes: []string{"succeeded", "failed", "not_started", "not_started"},
			wantStderr:   []string{signalLine("SIGHUP")},
		},
		{
			// A question that waits for its answer is ended: nothing is
			// recorded for its server, and no further question is asked.
			name: "interrupt_during_a_question", hosts: answering,
			in:        invocation{args: []string{"server", "trust", "--servers", "web", "--no-color"}, signals: &signalPlan{at: whenAsked, send: []os.Signal{syscall.SIGINT}}},
			wantClass: exit.Interrupted, wantCode: exit.InterruptedSignal,
			wantContacted: []string{addressWeb1, addressWeb2},
			wantOutcomes:  []string{"failed", "failed"},
			wantStdout:    []string{"web1: not trusted (interrupted.signal)\n", "web2: not trusted (interrupted.signal)\n"},
			wantStderr: []string{
				"Type \"yes\" to confirm: \n" + signalLine("SIGINT") + "\n",
				"the signal SIGINT was received while the host keys of the server web1 waited for their confirmation",
				"the work on the servers web1 and web2 was ended; nothing was recorded for these servers",
			},
		},
		{
			// The signal ends the wait for the lock of the project file,
			// before anything of a change is written.
			name: "interrupt_while_the_lock_of_the_project_file_is_awaited", configuration: oneServerConfiguration, lockHeld: true,
			hosts:     map[string]standInHost{addressWeb1: {Keys: offered(web1)}},
			in:        invocation{args: []string{"server", "trust", "--accept-new"}, signals: &signalPlan{at: whenLockAwaited, send: []os.Signal{syscall.SIGINT}}},
			wantClass: exit.Interrupted, wantCode: exit.InterruptedSignal,
			wantContacted: []string{addressWeb1},
			wantOutcomes:  []string{"failed"},
			wantStderr:    []string{signalLine("SIGINT"), "the signal SIGINT was received while the host keys of the server web1 were being recorded"},
		},
		{
			// The limit of --timeout is not reached: the end is that of
			// the signal, with its code and its class.
			name: "interrupt_with_a_limit_of_the_invocation", recorded: recorded, hosts: hanging,
			in:        invocation{args: slices.Concat(oneAtATime, []string{"--timeout", "1h"}), signals: &signalPlan{at: whenClientHangs, send: []os.Signal{syscall.SIGINT}}},
			wantClass: exit.Interrupted, wantCode: exit.InterruptedSignal,
			wantFile: recorded, wantContacted: []string{addressWeb1, addressWeb2},
			wantOutcomes: []string{"succeeded", "failed", "not_started", "not_started"},
			wantStderr:   []string{signalLine("SIGINT"), "(interrupted.signal)"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) { tt.run(t, golden) })
	}
}

// A signal that arrives after the work of the command has finished is
// stated and changes neither the result nor the exit class.
//
// Case CLI-032-4, for server trust.
//
// Spec: CLI-032
func TestSignal_AfterTheWorkOfServerTrust(t *testing.T) {
	golden := goldenFolder(t, "signals")
	web1 := hostKey(t, 1)
	hosts := map[string]standInHost{addressWeb1: {Keys: offered(web1)}}
	afterTheWork := &signalPlan{at: whenResultWritten, send: []os.Signal{syscall.SIGINT}}
	tests := []signalCase{
		{
			name: "interrupt_after_the_last_server", configuration: oneServerConfiguration, hosts: hosts,
			in:        invocation{args: []string{"server", "trust", "--accept-new"}, signals: afterTheWork},
			wantClass: exit.Success,
			wantFile:  knownHostsLine(addressWeb1, web1, "web1"), wantContacted: []string{addressWeb1},
			wantOutcomes: []string{"succeeded"},
			wantStdout:   []string{"web1: recorded, not verified\n", ".starshift/known_hosts trusts 1 of 1 selected server.\n"},
			wantStderr:   []string{signalLine("SIGINT")},
		},
		{
			// The class of a result that is a refusal stays as well.
			name: "interrupt_after_a_server_was_refused", configuration: oneServerConfiguration, hosts: hosts,
			in:        invocation{args: []string{"server", "trust"}, signals: afterTheWork},
			wantClass: exit.Refused, wantCode: exit.ConfirmationRequired,
			wantContacted: []string{addressWeb1},
			wantOutcomes:  []string{"failed"},
			wantStderr:    []string{signalLine("SIGINT"), "(confirmation.required)"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) { tt.run(t, golden) })
	}
}

// A second signal during the orderly stop, and the limit of the orderly
// stop, end the invocation at once: one line states it, which for a
// command that changes no server says so and names the one next action,
// nothing more is written, no process and no runtime directory stays behind, and the exit
// class is that of the first signal. Standard output takes nothing in
// these runs, so that the orderly stop cannot end before the second
// signal.
//
// Case CLI-033-1, as far as server trust shows it: the command has no
// operation identifier and runs no hook.
//
// Spec: CLI-033
// Spec: CLI-032
func TestSignal_EndAtOnce(t *testing.T) {
	golden := goldenFolder(t, "signals")
	hosts := map[string]standInHost{addressWeb1: {Hang: true}}
	const atOnce = "ending at once; the command changes no server; next: run the command again\n"
	tests := []struct {
		name      string
		send      []os.Signal
		limit     bool
		wantClass exit.Class
		wantLines []string
	}{
		{
			name: "two_interrupts", send: []os.Signal{syscall.SIGINT, syscall.SIGINT},
			wantClass: exit.Interrupted, wantLines: []string{signalLine("SIGINT"), "SIGINT received again: " + atOnce},
		},
		{
			// The exit class follows the first signal.
			name: "interrupt_then_termination", send: []os.Signal{syscall.SIGINT, syscall.SIGTERM},
			wantClass: exit.Interrupted, wantLines: []string{signalLine("SIGINT"), "SIGTERM received again: " + atOnce},
		},
		{
			name: "termination_then_interrupt", send: []os.Signal{syscall.SIGTERM, syscall.SIGINT},
			wantClass: exit.Terminated, wantLines: []string{signalLine("SIGTERM"), "SIGINT received again: " + atOnce},
		},
		{
			name: "limit_of_the_orderly_stop", send: []os.Signal{syscall.SIGINT}, limit: true,
			wantClass: exit.Interrupted, wantLines: []string{signalLine("SIGINT"), "the orderly stop did not end within 60s: " + atOnce},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newSite(t, map[string]string{"starshift.yaml": oneServerConfiguration}, hosts)
			in := invocation{
				args: []string{"server", "trust", "--accept-new"}, env: isolated(),
				signals:      &signalPlan{at: whenClientHangs, send: tt.send},
				stdoutBlocks: true, limitReached: tt.limit,
			}
			got := s.run(in)
			golden.check(t, tt.name+".golden", s.transcript(in, got))
			if got.class != tt.wantClass {
				t.Errorf("exit class: got %d, want %d", got.class, tt.wantClass)
			}
			want := "Reading the host keys of 1 server of the environment default: web1.\n" + strings.Join(tt.wantLines, "")
			if got.stderr != want {
				t.Errorf("standard error:\n got %q\nwant %q", got.stderr, want)
			}
			if got.stdout != "" {
				t.Errorf("standard output: got %q, want nothing", got.stdout)
			}
			if left := s.leftovers(); len(left) != 0 {
				t.Errorf("after the run: got %q, want no runtime directory", left)
			}
			if _, exists := s.projectFile(); exists {
				t.Errorf("project file: got one, want nothing recorded")
			}
		})
	}
}

// heldLine is a standard error that keeps the line of the end at once
// waiting until it is let go, as a slow terminal does.
type heldLine struct {
	lockedBuffer
	held, release chan struct{}
}

func (h *heldLine) Write(p []byte) (int, error) {
	if strings.Contains(string(p), "ending at once") {
		close(h.held)
		<-h.release
	}
	return h.lockedBuffer.Write(p)
}

// From the end at once on, nothing of the command is written, also what it
// finishes while the line of that end is still being written. The line is
// written past the closed streams, by the frame and by a presentation.
//
// Case CLI-033-4.
//
// Spec: CLI-033
// Spec: CLI-032
func TestSignal_NothingOfTheCommandAfterTheEndAtOnce(t *testing.T) {
	for _, tt := range []struct {
		name      string
		limit     bool
		presented bool
		want      string
	}{
		{name: "second_signal", want: "SIGTERM received again: ending at once; the command changes no server; next: run the command again\n"},
		{name: "limit_of_the_orderly_stop", limit: true, want: "the orderly stop did not end within 60s: ending at once; the command changes no server; next: run the command again\n"},
		{name: "second_signal_with_a_presentation", presented: true, want: "SIGTERM received again: ending at once; the state on servers can be incomplete; operation 0123456789abcdef; next: starshift status, starshift recover, or run the command again\n"},
		{name: "limit_with_a_presentation", limit: true, presented: true, want: "the orderly stop did not end within 60s: ending at once; the state on servers can be incomplete; operation 0123456789abcdef; next: starshift status, starshift recover, or run the command again\n"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			limit, signals := make(chan time.Time), make(chan os.Signal, 1)
			stdout := &lockedBuffer{}
			stderr := &heldLine{held: make(chan struct{}), release: make(chan struct{})}
			ended := make(chan struct{})
			a := &app{inv: Invocation{
				Stdout: stdout, Stderr: stderr, Signals: signals,
				hooks: frameHooks{after: func(time.Duration) <-chan time.Time { return limit }, ended: func() { close(ended) }},
			}}
			a.guard()
			err := a.supervise(t.Context(), func(ctx context.Context) error {
				if tt.presented {
					run := output.NewRun(output.RunSetup{
						Header: output.Header{Operation: "0123456789abcdef"}, Stderr: a.inv.Stderr,
						Settings: output.Settings{Progress: output.PlainLines},
						Now:      func() time.Time { return time.Date(2026, 12, 29, 10, 15, 2, 0, time.UTC) },
					})
					defer a.ending.present(run)()
				}
				if !a.ending.enter() {
					return errors.New("the work could not begin")
				}
				signals <- syscall.SIGINT
				<-ctx.Done()
				if tt.limit {
					limit <- time.Time{}
				} else {
					signals <- syscall.SIGTERM
				}
				<-stderr.held
				_, err := io.WriteString(a.inv.Stdout, "the report of the command\n")
				close(stderr.release)
				_, second := io.WriteString(a.inv.Stderr, "an error of the command\n")
				return errors.Join(err, second)
			})
			<-ended
			if got := exit.ClassOf(err); got != exit.Interrupted {
				t.Errorf("supervise: got the exit class %d and the error %v, want 130", got, err)
			}
			if got := stdout.String(); got != "" {
				t.Errorf("standard output: got %q, want nothing of the command after the end at once", got)
			}
			// A presentation starts each line with its time.
			want := signalLine("SIGINT") + tt.want
			if got := strings.ReplaceAll(stderr.String(), "2026-12-29T10:15:02Z ", ""); got != want {
				t.Errorf("standard error:\n got %q\nwant %q", got, want)
			}
		})
	}
}

// A command that contacts no server has nothing to stop in an orderly
// way: the first signal ends it at once, with the exit class of the
// signal, without a result and without a line about stopping.
//
// Spec: CLI-032
// Spec: CLI-028
func TestSignal_StaticCommands(t *testing.T) {
	golden := goldenFolder(t, "signals")
	tests := []struct {
		name      string
		args      []string
		signal    os.Signal
		wantClass exit.Class
	}{
		{name: "version", args: []string{"version"}, signal: syscall.SIGINT, wantClass: exit.Interrupted},
		{name: "version_as_json", args: []string{"version", "--output", "json"}, signal: syscall.SIGTERM, wantClass: exit.Terminated},
		{name: "config_validate", args: []string{"config", "validate"}, signal: syscall.SIGINT, wantClass: exit.Interrupted},
		{name: "config_show", args: []string{"config", "show"}, signal: syscall.SIGHUP, wantClass: exit.Terminated},
		{name: "help", args: []string{"--help"}, signal: syscall.SIGINT, wantClass: exit.Interrupted},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newSite(t, map[string]string{"starshift.yaml": oneServerConfiguration}, nil)
			// The signal arrives while the command writes its result to a
			// standard output that takes nothing.
			in := invocation{args: tt.args, signals: &signalPlan{at: whenResultWritten, send: []os.Signal{tt.signal}}, stdoutBlocks: true}
			got := s.run(in)
			golden.check(t, "static_"+tt.name+".golden", s.transcript(in, got))
			if got.class != tt.wantClass || codeOf(got.err) != string(exit.InterruptedSignal) {
				t.Errorf("run: got the exit class %d and the code %q, want %d and %q", got.class, codeOf(got.err), tt.wantClass, exit.InterruptedSignal)
			}
			if got.stdout != "" || got.stderr != "" {
				t.Errorf("output: got %q on standard output and %q on standard error, want nothing on either", got.stdout, got.stderr)
			}
			if starts := s.starts(); len(starts) != 0 || len(s.leftovers()) != 0 {
				t.Errorf("after the run: got %d starts of the client and the runtime directories %q, want none", len(starts), s.leftovers())
			}
		})
	}
}

// The limit of --timeout ends the work as a first signal does, and is
// told apart from a signal: the error is timeout.invocation with exit
// class 1, the work in progress is ended, and a server that was not
// started has the result not_started.
//
// Spec: CLI-009
// Spec: HST-042
func TestServerTrust_LimitOfTheInvocationWithServersNotStarted(t *testing.T) {
	golden := goldenFolder(t, "signals")
	web1 := hostKey(t, 1)
	recorded := knownHostsLine(addressWeb1, web1, "web1")
	tt := signalCase{
		name: "limit_of_the_invocation_while_servers_are_contacted", recorded: recorded,
		hosts: map[string]standInHost{
			addressWeb1: {Keys: offered(web1)},
			addressWeb2: {Port: 2222, Hang: true},
		},
		in:        invocation{args: []string{"server", "trust", "--accept-new", "--connect-parallel", "1", "--timeout", "1s"}, clock: true, limitHeld: true},
		wantClass: exit.Failed, wantCode: exit.TimeoutInvocation,
		wantFile: recorded, wantContacted: []string{addressWeb1, addressWeb2},
		wantOutcomes: []string{"succeeded", "failed", "not_started", "not_started"},
		wantStdout:   []string{"web2: not trusted (timeout.invocation)\n", "db1: not started (timeout.invocation)\n"},
		wantStderr: []string{
			"Error: the time limit of the invocation was reached: --timeout 1s (timeout.invocation)\n",
			"ended it while the host keys of the server web2 were being read",
			"no work was started on the servers db1 and tools",
		},
	}
	tt.run(t, golden)
}

// The limit of --timeout passes on the clock. The other tests of the
// limit make it pass at the moment at which a stand-in hangs, so that the
// step that it ends does not depend on the load of the machine. This
// test leaves the limit to the clock, and so checks only what holds at
// every step: the error, its exit class, and no runtime directory and no
// stand-in left behind.
//
// Spec: CLI-009
func TestServerTrust_LimitOfTheInvocationOnTheClock(t *testing.T) {
	s := newSite(t, map[string]string{"starshift.yaml": oneServerConfiguration}, map[string]standInHost{addressWeb1: {Hang: true}})
	got := s.run(invocation{args: []string{"server", "trust", "--accept-new", "--timeout", "1s"}, env: isolated(), clock: true})
	want := "Error: the time limit of the invocation was reached: --timeout 1s (timeout.invocation)\n"
	if got.class != exit.Failed || codeOf(got.err) != string(exit.TimeoutInvocation) || !strings.Contains(got.stderr, want) {
		t.Errorf("run: got the exit class %d, the code %q and the standard error %q, want %d, %q and the line %q", got.class, codeOf(got.err), got.stderr, exit.Failed, exit.TimeoutInvocation, want)
	}
	if left := s.leftovers(); len(left) != 0 {
		t.Errorf("after the run: got %q, want no runtime directory", left)
	}
}

// The orderly stop that the limit of --timeout begins is bounded as the
// stop after a signal is: at its limit the invocation ends at once. No
// signal was received, so the error is timeout.invocation with exit
// class 1. Standard output takes nothing in this run, so that the orderly
// stop cannot end.
//
// Spec: CLI-009
// Spec: CLI-032
func TestServerTrust_OrderlyStopAfterTheLimitOfTheInvocationThatDoesNotEnd(t *testing.T) {
	golden := goldenFolder(t, "signals")
	s := newSite(t, map[string]string{"starshift.yaml": oneServerConfiguration}, map[string]standInHost{addressWeb1: {Hang: true}})
	in := invocation{
		args: []string{"server", "trust", "--accept-new", "--timeout", "1s"}, env: isolated(), clock: true, limitHeld: true,
		stdoutBlocks: true, limitReached: true,
	}
	got := s.run(in)
	golden.check(t, "limit_of_the_orderly_stop_after_the_limit_of_the_invocation.golden", s.transcript(in, got))
	if got.class != exit.Failed || codeOf(got.err) != string(exit.TimeoutInvocation) {
		t.Errorf("run: got the exit class %d and the code %q, want %d and %q", got.class, codeOf(got.err), exit.Failed, exit.TimeoutInvocation)
	}
	want := "Reading the host keys of 1 server of the environment default: web1.\n" +
		"the orderly stop did not end within 60s: ending at once; the command changes no server; next: run the command again\n"
	if got.stdout != "" || got.stderr != want {
		t.Errorf("output: got %q on standard output and %q on standard error, want nothing and %q", got.stdout, got.stderr, want)
	}
	if left := s.leftovers(); len(left) != 0 {
		t.Errorf("after the run: got %q, want no runtime directory", left)
	}
}

// The bound of the orderly stop does not count the hook entries that run
// after the operation: when it passes while they run, the invocation goes
// on. Before them it ends the invocation at once.
//
// Spec: CLI-032, HKS-013
func TestSignal_LimitOfTheOrderlyStopDuringTheLastHookEntries(t *testing.T) {
	for _, tt := range []struct {
		name    string
		closing bool
		want    exit.Class
	}{
		{name: "during_the_entries", closing: true, want: exit.Success},
		{name: "before_the_entries", want: exit.Interrupted},
	} {
		t.Run(tt.name, func(t *testing.T) {
			limit, signals, left := make(chan time.Time), make(chan os.Signal, 1), make(chan struct{})
			a := &app{inv: Invocation{
				Stdout: io.Discard, Stderr: io.Discard, Signals: signals,
				hooks: frameHooks{after: func(time.Duration) <-chan time.Time { return limit }},
			}}
			a.guard()
			defer close(left)
			err := a.supervise(t.Context(), func(ctx context.Context) error {
				if !a.ending.enter() {
					return errors.New("the work could not begin")
				}
				signals <- syscall.SIGINT
				<-ctx.Done()
				if tt.closing {
					a.ending.after()
				}
				limit <- time.Time{}
				if !tt.closing {
					<-left
				}
				return nil
			})
			if got := exit.ClassOf(err); got != tt.want {
				t.Errorf("supervise: got the exit class %d and the error %v, want %d", got, err, tt.want)
			}
		})
	}
}

// A deployment that a signal ends before its operation began runs the
// entries of on-failure and finally with the outcome interrupted, and the
// document holds their results. The entries of the other hook points do
// not run.
//
// Spec: HKS-004, HKS-013, HKS-014, HKS-016, CLI-023, CLI-032
func TestSignal_HookEntriesOfADeployment(t *testing.T) {
	const entry = `"echo \"$STARSHIFT_HOOK $STARSHIFT_OUTCOME $STARSHIFT_EXIT_CODE $STARSHIFT_FAILED_PHASE $STARSHIFT_VERSION $STARSHIFT_SERVERS $(pwd -P)\" >>notes"`
	s := newSite(t, map[string]string{"starshift.yaml": oneServerConfiguration + "hooks:\n  pre-deploy: [" + entry + "]\n  on-failure: [" + entry + "]\n  finally: [" + entry + "]\n"},
		map[string]standInHost{addressWeb1: {Connection: standInConnection{Hang: true}}})
	// The stand-in of the client is found before every program of the
	// machine.
	s.env["PATH"] += string(os.PathListSeparator) + os.Getenv("PATH")
	got := s.run(invocation{args: []string{"deploy", "--version", "1.4.0", "--yes", "--output", "json"}, env: isolated(), clock: true, signals: &signalPlan{at: whenClientHangs, send: []os.Signal{syscall.SIGINT}}})
	if got.class != exit.Interrupted {
		t.Fatalf("deploy: got the exit class %d and %q, want 130", got.class, got.stderr)
	}
	notes, err := os.ReadFile(filepath.Join(s.project, "notes"))
	if err != nil {
		t.Fatalf("read the notes of the entries: got error %v and the output %q, want none", err, got.stderr)
	}
	// The entries run in the project directory. They print it with every
	// link resolved: on macOS the temporary directory lies behind one.
	project, err := filepath.EvalSymlinks(s.project)
	if err != nil {
		t.Fatalf("resolve the project directory: got error %v, want none", err)
	}
	want := "on-failure interrupted 130 lock 1.4.0 web1 " + project + "\nfinally interrupted 130 lock 1.4.0 web1 " + project + "\n"
	if string(notes) != want {
		t.Errorf("entries that ran: got %q, want %q", notes, want)
	}
	doc := decode(t, got.stdout)
	entries, _ := doc["hooks"].([]any)
	if doc["outcome"] != "interrupted" || len(entries) != 2 {
		t.Fatalf("document: got the outcome %v and the entries %v, want interrupted and two entries", doc["outcome"], entries)
	}
	for index, point := range []string{"on-failure", "finally"} {
		result, _ := entries[index].(map[string]any)
		if result["hook_point"] != point || result["entry"] != point+"[1]" || result["in"] != "local" || result["status"] != "succeeded" || result["exit_status"] != float64(0) {
			t.Errorf("entry %d of the document: got %v, want that of %s with the status succeeded", index+1, result, point)
		}
	}
	for _, line := range []string{"hook on-failure[1]: started on the operator machine", "hook finally[1]: succeeded"} {
		if !strings.Contains(got.stderr, line) {
			t.Errorf("standard error: got no %q in %q", line, got.stderr)
		}
	}
}
