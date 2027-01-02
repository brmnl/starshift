package transport

import (
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/exit"
)

// exampleCommand is the remote command of the tests that start no client
// but the stand-in.
const exampleCommand = "bash -c 'read -r line; echo \"$line\"'"

func remoteCommand(t *testing.T) Command {
	t.Helper()
	command, err := NewCommand(exampleCommand)
	if err != nil {
		t.Fatalf("NewCommand: got the error %v, want none", err)
	}
	return command
}

// Spec: HST-036, SEC-015
func TestNewCommand(t *testing.T) {
	tests := []struct {
		name  string
		text  constantText
		valid bool
	}{
		{name: "relay_command", text: "env -u DOCKER_HOST -u DOCKER_CONTEXT docker --host unix:///var/run/docker.sock system dial-stdio", valid: true},
		{name: "shell_that_reads_a_script", text: "bash -s", valid: true},
		{name: "begins_with_a_hyphen", text: "-V", valid: true},
		{name: "one_character", text: "w", valid: true},
		{name: "longest", text: constantText(strings.Repeat("a", 4096)), valid: true},
		{name: "empty", text: ""},
		{name: "too_long", text: constantText(strings.Repeat("a", 4097))},
		{name: "leading_space", text: " bash"},
		{name: "trailing_space", text: "bash "},
		{name: "line_feed", text: "bash\nreboot"},
		{name: "carriage_return", text: "bash\rreboot"},
		{name: "tab", text: "bash\t-s"},
		{name: "null_byte", text: "bash\x00"},
		{name: "escape", text: "bash\x1b[0m"},
		{name: "delete", text: "bash\x7f"},
		{name: "not_ascii", text: "echo grüezi"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := NewCommand(test.text)
			if test.valid {
				if err != nil || got.String() != string(test.text) {
					t.Errorf("NewCommand: got %q and the error %v, want the text unchanged", got, err)
				}
				return
			}
			if err == nil || got.String() != "" {
				t.Errorf("NewCommand(%q): got %q and no error, want an error", test.text, got)
			}
		})
	}
}

// Spec: HST-012, HST-036, SEC-015, SEC-016
func TestStart_Arguments(t *testing.T) {
	tests := []struct {
		name     string
		settings Settings
	}{
		{name: "session_without_terminal", settings: Settings{Profile: ProfileIsolated}},
		{name: "session_with_terminal", settings: Settings{Profile: ProfileOperator, Interactive: true}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			servers := []Server{{Name: "web1", Host: "203.0.113.10", User: "deploy", IdentityFile: keyFile(t)}}
			f := newFake(t, behaviour{}, test.settings, servers)
			connection, err := f.dialer.Connect(context.Background(), Target{Server: "web1", Agent: true})
			if err != nil {
				t.Fatalf("Connect: got the error %v, want none", err)
			}
			f.note(connection)
			session, err := connection.Start(context.Background(), remoteCommand(t))
			if err != nil {
				t.Fatalf("Start: got the error %v, want none", err)
			}
			// A value with characters that a shell would interpret travels
			// on standard input and comes back unchanged.
			const value = "a value; $(touch /tmp/pwned) `id` 'quoted' \"double\" \\ \x00\xff\n"
			var group sync.WaitGroup
			group.Go(func() {
				_, _ = io.WriteString(session.Stdin(), value)
				_ = session.Stdin().Close()
			})
			content, err := io.ReadAll(session.Stdout())
			group.Wait()
			if err != nil || string(content) != value {
				t.Errorf("standard output: got %q and %v, want the value that was written, %q", content, err, value)
			}
			if err := session.Wait(); err != nil {
				t.Errorf("Wait: got %v, want none", err)
			}
			if err := session.Close(); err != nil {
				t.Errorf("Close: got %v, want none", err)
			}

			all := starts(t, f.directory)
			got := all[len(all)-1]
			goldenArguments(t, test.name, f, got.Args)
			want := append([]string{"-F", generatedFile(t, f, got.Args)}, wantCommandLine(test.settings.Interactive)...)
			if !slices.Equal(got.Args[:len(want)], want) {
				t.Errorf("start of the arguments: got %q, want the generated file and the enforced options, %q", got.Args[:len(want)], want)
			}
			// The constant command is one argument after the destination,
			// and no argument holds the value.
			if n := len(got.Args); got.Args[n-3] != "--" || got.Args[n-2] != "203.0.113.10" || got.Args[n-1] != exampleCommand {
				t.Errorf("end of the arguments: got %q, want \"--\", the destination and the command as one argument", got.Args[n-3:])
			}
			for _, argument := range got.Args {
				if strings.Contains(argument, "a value") || strings.Contains(argument, "pwned") {
					t.Errorf("argument %q: got a part of the value, want the value on standard input only", argument)
				}
			}
			if socket := argumentAfter(got.Args, "-S"); socket != connection.name || !recordedIn(t, got.Dir, f.runtime.Path()) {
				t.Errorf("control socket of the session: got %q in %s, want %q in the runtime directory", socket, got.Dir, connection.name)
			}
			if found := forwardings(got.Args); len(found) != 0 {
				t.Errorf("forwardings: got %q, want none", found)
			}
			// A session process trusts no host key, so that it can never
			// complete a connection of its own.
			for _, option := range []string{"UserKnownHostsFile=none", "GlobalKnownHostsFile=none", "KnownHostsCommand=none", "StrictHostKeyChecking=yes"} {
				if !slices.Contains(got.Args, option) {
					t.Errorf("arguments: got %q, want the option %s", got.Args, option)
				}
			}
			// The agent is for the client that authenticates only.
			if want := []string{"PATH=" + f.directory, "HOME=/home/operator", "USER=operator", "LOGNAME=operator"}; !slices.Equal(got.Env, want) {
				t.Errorf("environment of the session: got %q, want %q", got.Env, want)
			}
			// The log of the session is removed when the session has ended.
			if log := argumentAfter(got.Args, "-E"); log == "" || exists(t, f.runtime.Path()+"/"+log) {
				t.Errorf("log of the session: got %q, want a file in the runtime directory that is removed after the session", log)
			}
		})
	}
}

// Spec: HST-039, HST-041
func TestSession_Outcomes(t *testing.T) {
	tests := []struct {
		name      string
		behaviour behaviour
		// check looks at the outcome of the session.
		check func(*testing.T, error)
	}{
		{
			name: "status_zero",
			check: func(t *testing.T, outcome error) {
				t.Helper()
				if outcome != nil {
					t.Errorf("outcome: got %v, want none", outcome)
				}
			},
		},
		{
			name:      "status_of_the_command",
			behaviour: behaviour{SessionStatus: 3},
			check: func(t *testing.T, outcome error) {
				t.Helper()
				var failed *CommandError
				if !errors.As(outcome, &failed) || failed.Status != 3 || !strings.Contains(failed.Error(), "3") {
					t.Errorf("outcome: got %v, want a command error with the status 3", outcome)
				}
			},
		},
		{
			name:      "status_255_of_the_command",
			behaviour: behaviour{SessionStatus: 255},
			check: func(t *testing.T, outcome error) {
				t.Helper()
				var failed *CommandError
				if !errors.As(outcome, &failed) || failed.Status != 255 {
					t.Errorf("outcome: got %v, want a command error with the status 255, because the master runs and the client wrote nothing", outcome)
				}
			},
		},
		{
			name:      "session_refused_by_the_server",
			behaviour: behaviour{SessionStatus: 255, SessionLog: "mux_client_request_session: session request failed: Session open refused by peer\r\nHost key verification failed.\r\n"},
			check: func(t *testing.T, outcome error) {
				t.Helper()
				e := structured(t, outcome)
				if e.Code != exit.SSHSessionLimit || e.Class != exit.Refused || e.Scope.Server != "web1" || !strings.Contains(e.Cause+e.Next[0].Action, "8") {
					t.Errorf("outcome: got %+v, want the code %s, the class %d, the server web1 and the 8 sessions that are needed", e, exit.SSHSessionLimit, exit.Refused)
				}
			},
		},
		{
			name:      "failure_of_the_client_that_is_not_recognised",
			behaviour: behaviour{SessionStatus: 255, SessionLog: "mux_client_request_session: something new\r\n"},
			check: func(t *testing.T, outcome error) {
				t.Helper()
				e := structured(t, outcome)
				if e.Code != exit.SSHUnclassified || !strings.Contains(e.Cause, "something new") {
					t.Errorf("outcome: got %+v, want the code %s and the text of the client", e, exit.SSHUnclassified)
				}
			},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			f := newFake(t, behaviour{}, Settings{}, exampleServers(1))
			connection := f.connect("web1")
			f.behave(test.behaviour)
			session, err := connection.Start(context.Background(), remoteCommand(t))
			if err != nil {
				t.Fatalf("Start: got the error %v, want none", err)
			}
			if err := session.Stdin().Close(); err != nil {
				t.Fatalf("closing the input: %v", err)
			}
			test.check(t, session.Wait())
			test.check(t, session.Wait())
			if err := session.Close(); err != nil {
				t.Errorf("Close: got %v, want none", err)
			}
			// A session that failed leaves the connection in use.
			select {
			case <-connection.Lost():
				t.Errorf("Lost: got a closed channel, want an open one")
			default:
			}
		})
	}

	t.Run("master_gone_during_the_session", func(t *testing.T) {
		f := newFake(t, behaviour{}, Settings{}, exampleServers(1))
		connection := f.connect("web1")
		f.behave(behaviour{SessionStatus: 255})
		session, err := connection.Start(context.Background(), remoteCommand(t))
		if err != nil {
			t.Fatalf("Start: got the error %v, want none", err)
		}
		// The master ends while the session is open.
		if _, err := f.dialer.control(context.Background(), controlArguments(controlExit, connection.name, connection.destination)); err != nil {
			t.Fatalf("ending the master: %v", err)
		}
		if err := session.Stdin().Close(); err != nil {
			t.Fatalf("closing the input: %v", err)
		}
		var lost *ConnectionLostError
		var failed *CommandError
		if outcome := session.Wait(); !errors.As(outcome, &lost) || lost.Server != "web1" || errors.As(outcome, &failed) {
			t.Errorf("outcome: got %v, want a lost connection to web1 and no command error", outcome)
		}
		if err := session.Close(); err != nil {
			t.Errorf("Close: got %v, want none", err)
		}
		select {
		case <-connection.Lost():
		default:
			t.Errorf("Lost: got an open channel, want a closed one")
		}
	})

	t.Run("ended_by_its_deadline", func(t *testing.T) {
		f := newFake(t, behaviour{}, Settings{}, exampleServers(1))
		connection := f.connect("web1")
		f.behave(behaviour{SessionHang: true})
		// The time is taken first: the deadline counts from the next line on.
		begin := time.Now()
		ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
		defer cancel()
		session, err := connection.Start(ctx, remoteCommand(t))
		if err != nil {
			t.Fatalf("Start: got the error %v, want none", err)
		}
		outcome := session.Wait()
		if !errors.Is(outcome, context.DeadlineExceeded) {
			t.Errorf("outcome: got %v, want an error that wraps context.DeadlineExceeded", outcome)
		}
		if elapsed := time.Since(begin); elapsed < 300*time.Millisecond || elapsed > 20*time.Second {
			t.Errorf("end of the session: got %s, want about 300ms", elapsed.Round(time.Millisecond))
		}
		if _, err := io.ReadAll(session.Stdout()); err != nil {
			t.Errorf("standard output after the deadline: got the error %v, want its end", err)
		}
		if err := session.Close(); err != nil {
			t.Errorf("Close: got %v, want none", err)
		}
		select {
		case <-connection.Lost():
			t.Errorf("Lost: got a closed channel after the deadline of one session, want an open one")
		default:
		}
	})

	t.Run("closed_with_the_connection", func(t *testing.T) {
		f := newFake(t, behaviour{}, Settings{}, exampleServers(1))
		connection := f.connect("web1")
		f.behave(behaviour{SessionHang: true})
		session, err := connection.Start(context.Background(), remoteCommand(t))
		if err != nil {
			t.Fatalf("Start: got the error %v, want none", err)
		}
		if err := connection.Close(context.Background()); err != nil {
			t.Fatalf("Close of the connection: got the error %v, want none", err)
		}
		if outcome := session.Wait(); !errors.Is(outcome, ErrConnectionClosed) {
			t.Errorf("outcome: got %v, want ErrConnectionClosed", outcome)
		}
		if _, err := connection.Start(context.Background(), remoteCommand(t)); !errors.Is(err, ErrConnectionClosed) {
			t.Errorf("Start after Close: got %v, want ErrConnectionClosed", err)
		}
	})

	t.Run("no_command", func(t *testing.T) {
		f := newFake(t, behaviour{}, Settings{}, exampleServers(1))
		connection := f.connect("web1")
		if session, err := connection.Start(context.Background(), Command{}); err == nil || session != nil {
			t.Errorf("Start without a command: got %v and the error %v, want no session and an error", session, err)
		}
	})
}

// Spec: HST-039
func TestStart_Places(t *testing.T) {
	f := newFake(t, behaviour{}, Settings{}, exampleServers(2))
	connection, other := f.connect("web1"), f.connect("web2")
	if MaxSessions != 8 || cap(connection.places) != 8 {
		t.Fatalf("sessions at the same time on one server: got %d places, want 8", cap(connection.places))
	}
	// Eight sessions are open: the stand-in waits for the end of its input.
	open := make([]*Session, 0, MaxSessions)
	for range MaxSessions {
		session, err := connection.Start(context.Background(), remoteCommand(t))
		if err != nil {
			t.Fatalf("Start: got the error %v, want none", err)
		}
		open = append(open, session)
	}
	sessions := func() int {
		n := 0
		for _, r := range starts(t, f.directory) {
			if len(r.Args) > 0 && r.Args[len(r.Args)-1] == exampleCommand && argumentAfter(r.Args, "-S") == connection.name {
				n++
			}
		}
		return n
	}
	// A client records its start a moment after it was started.
	settled := func(want int) int {
		deadline := time.Now().Add(10 * time.Second)
		for sessions() < want && time.Now().Before(deadline) {
			time.Sleep(20 * time.Millisecond)
		}
		return sessions()
	}
	if got := settled(MaxSessions); got != MaxSessions {
		t.Fatalf("clients of sessions: got %d, want %d", got, MaxSessions)
	}

	// A ninth waits, and starts no client while it waits.
	type started struct {
		session *Session
		err     error
	}
	ninth := make(chan started, 1)
	go func() {
		session, err := connection.Start(context.Background(), remoteCommand(t))
		ninth <- started{session, err}
	}()
	select {
	case got := <-ninth:
		t.Fatalf("ninth session: got a start (%v) while eight are open, want it to wait", got.err)
	case <-time.After(300 * time.Millisecond):
	}
	if got := sessions(); got != MaxSessions {
		t.Errorf("clients of sessions while the ninth waits: got %d, want %d", got, MaxSessions)
	}
	// The limit holds for each server by itself.
	session, err := other.Start(context.Background(), remoteCommand(t))
	if err != nil {
		t.Fatalf("Start on another server: got the error %v, want none, because its places are free", err)
	}
	if err := session.Close(); err != nil {
		t.Errorf("Close: got %v, want none", err)
	}
	// A wait for a place ends with its context.
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	if _, err := connection.Start(ctx, remoteCommand(t)); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Start that waits beyond its deadline: got %v, want an error that wraps context.DeadlineExceeded", err)
	}
	cancel()

	// A place becomes free: the ninth starts.
	if err := open[0].Stdin().Close(); err != nil {
		t.Fatalf("closing the input: %v", err)
	}
	if err := open[0].Wait(); err != nil {
		t.Errorf("first session: got %v, want none", err)
	}
	select {
	case got := <-ninth:
		if got.err != nil {
			t.Fatalf("ninth session: got the error %v, want a start when a place is free", got.err)
		}
		open = append(open, got.session)
	case <-time.After(10 * time.Second):
		t.Fatalf("ninth session: got no start within 10s after a place was free")
	}
	if got := settled(MaxSessions + 1); got != MaxSessions+1 {
		t.Errorf("clients of sessions: got %d, want %d", got, MaxSessions+1)
	}
	for _, session := range open {
		if err := session.Close(); err != nil {
			t.Errorf("Close: got %v, want none", err)
		}
	}
	if got := len(connection.places); got != 0 {
		t.Errorf("places in use after every session has ended: got %d, want 0", got)
	}
}

// A session of StartBeyond takes no place and waits for none: ten are
// open at once on one connection, a session of Start still finds its
// eight places, and the places are free when all have ended. The check
// that counts the sessions a server permits opens them (ssh.sessions).
//
// Spec: HST-044
func TestStartBeyond_TakesNoPlace(t *testing.T) {
	f := newFake(t, behaviour{}, Settings{}, exampleServers(1))
	connection := f.connect("web1")
	const wanted = 10
	open := make([]*Session, 0, wanted+MaxSessions)
	for range wanted {
		session, err := connection.StartBeyond(context.Background(), remoteCommand(t))
		if err != nil {
			t.Fatalf("StartBeyond: got the error %v, want none", err)
		}
		open = append(open, session)
	}
	if got := len(connection.places); got != 0 {
		t.Errorf("places in use while ten sessions beyond the places are open: got %d, want 0", got)
	}
	for range MaxSessions {
		session, err := connection.Start(context.Background(), remoteCommand(t))
		if err != nil {
			t.Fatalf("Start beside the sessions beyond the places: got the error %v, want none", err)
		}
		open = append(open, session)
	}
	for _, session := range open {
		if err := session.Close(); err != nil {
			t.Errorf("Close: got %v, want none", err)
		}
	}
	if got := len(connection.places); got != 0 {
		t.Errorf("places in use after every session has ended: got %d, want 0", got)
	}
	if session, err := connection.StartBeyond(context.Background(), Command{}); err == nil || session != nil {
		t.Errorf("StartBeyond without a command: got %v and the error %v, want no session and an error", session, err)
	}
}
