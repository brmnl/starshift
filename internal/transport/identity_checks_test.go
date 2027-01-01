package transport

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/exit"
)

// The texts that the client writes to its log while it authenticates, as
// OpenSSH 10.2 wrote them.
const (
	authenticatingLog = establishedLog +
		"debug1: Authenticating to 203.0.113.10:22 as 'deploy'\r\n" +
		"debug1: identity file /keys/deploy type 2\r\n" +
		"debug1: Authentications that can continue: publickey\r\n" +
		"debug1: Next authentication method: publickey\r\n"
	keyOfferedLog  = "debug1: Offering public key: /keys/deploy ED25519 SHA256:J6FrZ4Tn7q4jN0WbQ2gq0u9T3o2f6y1mB4n8l1cX5aE explicit\r\n"
	keyAcceptedLog = keyOfferedLog + "debug1: Server accepts key: /keys/deploy ED25519 SHA256:J6FrZ4Tn7q4jN0WbQ2gq0u9T3o2f6y1mB4n8l1cX5aE explicit\r\n"
	keyTriedLog    = "debug1: Trying private key: /keys/deploy\r\n"
	continueLog    = "debug1: Authentications that can continue: publickey\r\n"
	noMethodLog    = "debug1: No more authentication methods to try.\r\n" + deniedLog
	openModeLog    = "@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@\r\n" +
		"@         WARNING: UNPROTECTED PRIVATE KEY FILE!          @\r\n" +
		"@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@\r\n" +
		"Permissions 0644 for '/keys/deploy' are too open.\r\n" +
		"It is required that your private key files are NOT accessible by others.\r\n" +
		"This private key will be ignored.\r\n" +
		"Load key \"/keys/deploy\": bad permissions\r\n"
	unreadableLog = "Load key \"/keys/deploy\": Permission denied\r\n"
	noKeyLog      = "Load key \"/keys/deploy\": error in libcrypto\r\n"
	notFoundLog   = "no such identity: /keys/deploy: No such file or directory\r\n"
	notSearchLog  = "no such identity: /keys/deploy: Permission denied\r\n"

	// effectiveLog is what the client writes to standard error when it
	// does not accept a configuration file.
	effectiveLog = "/home/operator/.ssh/config: line 3: Bad configuration option: identityfiles\r\n" +
		"/home/operator/.ssh/config: terminating, 1 bad configuration options\r\n"

	// The placeholders are written in the golden files in place of the
	// folders of a test.
	keysPlaceholder = "<keys>"
	homePlaceholder = "<home>"
)

// keyFile creates a file with the modes 0600 in a new folder of the test
// and returns its path. The file holds no key: the stand-in reads no
// identity file.
func keyFile(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "deploy")
	if err := os.WriteFile(path, []byte("no key\n"), 0o600); err != nil {
		t.Fatalf("writing a key file: %v", err)
	}
	return path
}

// goldenError compares a structured error with a golden file. The pairs
// name the texts of a test that are written as placeholders.
func goldenError(t *testing.T, name string, e *exit.StructuredError, pairs ...string) {
	t.Helper()
	golden(t, "identity/"+name+".golden", errorText(e, pairs...))
}

// errorText returns a structured error as the text of a golden file. The
// pairs name the texts of a test that are written as placeholders.
func errorText(e *exit.StructuredError, pairs ...string) []byte {
	var b strings.Builder
	fmt.Fprintf(&b, "class: %d\ncode: %s\nserver: %s\nmessage: %s\ncause: %s\nobserved: %s\n", e.Class, e.Code, e.Scope.Server, e.Message, e.Cause, e.Observed)
	for _, action := range e.Next {
		fmt.Fprintf(&b, "next: %s\n", action.Action)
		if action.Command != "" {
			fmt.Fprintf(&b, "command: %s\n", action.Command)
		}
	}
	return []byte(strings.NewReplacer(pairs...).Replace(b.String()))
}

// withGenerated returns the starts of the stand-in that carry the
// generated file, without those that read the version.
func (f *fake) withGenerated() []record {
	f.t.Helper()
	var records []record
	for _, r := range starts(f.t, f.directory) {
		if strings.HasPrefix(argumentAfter(r.Args, "-F"), filepath.Join(f.runtime.Path(), "ssh_config")+".") {
			records = append(records, r)
		}
	}
	return records
}

// Spec: HST-020
func TestCheckIdentity_MissingFile(t *testing.T) {
	keys := t.TempDir()
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(keys, "file"), nil, 0o600); err != nil {
		t.Fatalf("writing a file: %v", err)
	}
	if err := os.Symlink(filepath.Join(keys, "nowhere"), filepath.Join(keys, "link")); err != nil {
		t.Fatalf("creating a link: %v", err)
	}
	tests := []struct {
		name     string
		identity string
		// path is the path on the operator machine.
		path   string
		golden bool
	}{
		{name: "absolute_path", identity: filepath.Join(keys, "deploy key 100%"), path: filepath.Join(keys, "deploy key 100%"), golden: true},
		{name: "path_in_the_home_directory", identity: "~/keys/deploy", path: filepath.Join(home, "keys", "deploy"), golden: true},
		{name: "link_to_no_file", identity: filepath.Join(keys, "link"), path: filepath.Join(keys, "link")},
		{name: "path_below_a_file", identity: filepath.Join(keys, "file", "deploy"), path: filepath.Join(keys, "file", "deploy")},
	}
	for _, test := range tests {
		for _, profile := range []Profile{ProfileOperator, ProfileIsolated} {
			t.Run(test.name+"/"+profile.String(), func(t *testing.T) {
				servers := []Server{
					{Name: "web1", Host: "203.0.113.10", User: "deploy", IdentityFile: test.identity},
					{Name: "web2", Host: "203.0.113.11", User: "deploy"},
				}
				// Another configuration file would add an identity: the
				// missing file is found first, without a start of the client.
				f := newFake(t, behaviour{Effective: effectiveOutput{Added: "identityfile ~/.ssh/other\n"}}, Settings{Profile: profile}, servers, sources{home: home})

				check := func(what string, err error) {
					t.Helper()
					e := structured(t, err)
					if e.Class != exit.InvalidConfiguration || e.Code != exit.ConfigInvalid || e.Scope.Server != "web1" {
						t.Errorf("%s: got the class %d, the code %s and the server %q, want %d, %s and web1", what, e.Class, e.Code, e.Scope.Server, exit.InvalidConfiguration, exit.ConfigInvalid)
					}
					if !strings.Contains(e.Message, "web1") || !strings.Contains(e.Message, fmt.Sprintf("%q", test.identity)) {
						t.Errorf("%s: got the message %q, want the server web1 and the path %q", what, e.Message, test.identity)
					}
					if !strings.Contains(e.Cause, fmt.Sprintf("%q", test.path)) {
						t.Errorf("%s: got the cause %q, want the path on the operator machine, %q", what, e.Cause, test.path)
					}
					if e.Observed != notStarted {
						t.Errorf("%s: got the observed state %q, want %q", what, e.Observed, notStarted)
					}
				}
				err := f.dialer.CheckIdentity(context.Background(), "web1")
				check("CheckIdentity", err)
				if test.golden && profile == ProfileIsolated {
					goldenError(t, "missing_"+test.name, structured(t, err), keys, keysPlaceholder, home, homePlaceholder)
				}
				connection, err := f.dialer.Connect(context.Background(), Target{Server: "web1"})
				if connection != nil {
					f.note(connection)
					t.Fatalf("Connect: got a connection, want none")
				}
				check("Connect", err)

				// A server with a missing identity file is not contacted, and
				// the other server of the invocation is.
				results := f.dialer.ConnectAll(context.Background(), []Target{{Server: "web1"}, {Server: "web2"}})
				check("ConnectAll", results[0].Err)
				if results[0].Connection != nil || results[0].Attempts != 0 {
					t.Errorf("ConnectAll for web1: got a connection: %t, and %d attempts, want none and 0", results[0].Connection != nil, results[0].Attempts)
				}
				if results[1].Err != nil || results[1].Connection == nil {
					t.Fatalf("ConnectAll for web2: got the error %v, want a connection", results[1].Err)
				}
				f.note(results[1].Connection)
				for _, start := range f.withGenerated() {
					if slices.Contains(start.Args, "203.0.113.10") {
						t.Errorf("starts of the client for web1: got %q, want none", start.Args)
					}
				}
			})
		}
	}

	t.Run("file_that_exists", func(t *testing.T) {
		for _, profile := range []Profile{ProfileOperator, ProfileIsolated} {
			servers := []Server{{Name: "web1", Host: "203.0.113.10", User: "deploy", IdentityFile: "~/keys/deploy key 100%"}}
			f := newFake(t, behaviour{}, Settings{Profile: profile}, servers, sources{home: home})
			if err := os.MkdirAll(filepath.Join(home, "keys"), 0o700); err != nil {
				t.Fatalf("creating the folder of the key: %v", err)
			}
			if err := os.WriteFile(filepath.Join(home, "keys", "deploy key 100%"), []byte("no key\n"), 0o600); err != nil {
				t.Fatalf("writing a key file: %v", err)
			}
			if err := f.dialer.CheckIdentity(context.Background(), "web1"); err != nil {
				t.Errorf("%s profile: CheckIdentity: got the error %v, want none", profile, err)
			}
			f.connect("web1")
		}
	})

	t.Run("server_without_identity_file", func(t *testing.T) {
		f := newFake(t, behaviour{Effective: effectiveOutput{Added: "identityfile ~/.ssh/other\n"}}, Settings{Profile: ProfileOperator}, exampleServers(1))
		if err := f.dialer.CheckIdentity(context.Background(), "web1"); err != nil {
			t.Errorf("CheckIdentity: got the error %v, want none", err)
		}
		// The identities are those of the operator: nothing is resolved.
		if got := f.withGenerated(); len(got) != 0 {
			t.Errorf("starts of the client: got %d, want none", len(got))
		}
		if err := f.dialer.CheckIdentity(context.Background(), "web9"); err == nil {
			t.Errorf("CheckIdentity for a server without a section: got no error, want one")
		}
	})
}

// Spec: HST-020
func TestCheckIdentity_NoFile(t *testing.T) {
	keys := t.TempDir()
	pipe := filepath.Join(keys, "pipe")
	if err := syscall.Mkfifo(pipe, 0o600); err != nil {
		t.Fatalf("creating a named pipe: %v", err)
	}
	tests := []struct {
		name     string
		identity string
		want     string
	}{
		{name: "directory", identity: keys, want: "a directory"},
		{name: "named_pipe", identity: pipe, want: "neither a file nor a directory"},
	}
	for _, test := range tests {
		for _, profile := range []Profile{ProfileOperator, ProfileIsolated} {
			t.Run(test.name+"/"+profile.String(), func(t *testing.T) {
				servers := []Server{{Name: "web1", Host: "203.0.113.10", User: "deploy", IdentityFile: test.identity}}
				f := newFake(t, behaviour{}, Settings{Profile: profile}, servers)
				connection, err := f.dialer.Connect(context.Background(), Target{Server: "web1"})
				if connection != nil {
					f.note(connection)
					t.Fatalf("Connect: got a connection, want none")
				}
				e := structured(t, err)
				if e.Class != exit.Refused || e.Code != exit.SSHIdentityUnusable || e.Scope.Server != "web1" {
					t.Errorf("error: got the class %d, the code %s and the server %q, want %d, %s and web1", e.Class, e.Code, e.Scope.Server, exit.Refused, exit.SSHIdentityUnusable)
				}
				if !strings.Contains(e.Cause, test.want) || !strings.Contains(e.Cause, fmt.Sprintf("%q", test.identity)) {
					t.Errorf("cause: got %q, want %q and the path", e.Cause, test.want)
				}
				// The client is not started for such a path.
				if got := f.withGenerated(); len(got) != 0 {
					t.Errorf("starts of the client: got %d, want none", len(got))
				}
				if profile == ProfileIsolated {
					goldenError(t, "no_file_"+test.name, e, keys, keysPlaceholder)
				}
			})
		}
	}
}

// Spec: HST-020
func TestCheckIdentity_Conflict(t *testing.T) {
	home := t.TempDir()
	keys := filepath.Join(home, "keys")
	if err := os.Mkdir(keys, 0o700); err != nil {
		t.Fatalf("creating the folder of the key: %v", err)
	}
	key := filepath.Join(keys, "deploy key 100%")
	if err := os.WriteFile(key, []byte("no key\n"), 0o600); err != nil {
		t.Fatalf("writing a key file: %v", err)
	}
	servers := func(identity string) []Server {
		return []Server{
			{Name: "web1", Host: "203.0.113.10", User: "deploy", Port: 2222, IdentityFile: identity},
			{Name: "web2", Host: "203.0.113.11", User: "deploy"},
		}
	}

	conflicts := []struct {
		name string
		// added holds what another configuration file adds for the hop.
		added string
		// want holds the entries that the error names.
		want   []string
		golden bool
	}{
		{
			name:   "identity_file",
			added:  "identityfile ~/.ssh/other\n",
			want:   []string{`the identity file "~/.ssh/other"`},
			golden: true,
		},
		{
			name:  "certificate_file",
			added: "certificatefile ~/.ssh/deploy-cert.pub\n",
			want:  []string{`the certificate file "~/.ssh/deploy-cert.pub"`},
		},
		{
			name:   "several_entries",
			added:  "identityfile ~/.ssh/other\nidentityfile /keys/with a space/second 100%%\nidentityfile none\ncertificatefile /keys/third-cert.pub\n",
			want:   []string{`the identity file "~/.ssh/other"`, `the identity file "/keys/with a space/second 100%%"`, `the certificate file "/keys/third-cert.pub"`},
			golden: true,
		},
		{
			// The path of such an entry depends on the hop.
			name:  "identity_file_with_a_token_of_the_client",
			added: "identityfile ~/.ssh/key_%h\n",
			want:  []string{`the identity file "~/.ssh/key_%h"`},
		},
		{
			name:  "identity_file_with_a_relative_path",
			added: "identityfile keys/deploy key 100%%\n",
			want:  []string{`the identity file "keys/deploy key 100%%"`},
		},
	}
	for _, test := range conflicts {
		t.Run(test.name, func(t *testing.T) {
			f := newFake(t, behaviour{Effective: effectiveOutput{Added: test.added}}, Settings{Profile: ProfileOperator, UserConfiguration: true}, servers(key), sources{home: home})
			check := func(what string, err error) {
				t.Helper()
				e := structured(t, err)
				if e.Class != exit.Refused || e.Code != exit.SSHIdentityConflict || e.Scope.Server != "web1" || e.Observed != notStarted {
					t.Errorf("%s: got the class %d, the code %s, the server %q and the observed state %q, want %d, %s, web1 and %q", what, e.Class, e.Code, e.Scope.Server, e.Observed, exit.Refused, exit.SSHIdentityConflict, notStarted)
				}
				// The server, the hop and each additional entry.
				for _, part := range append([]string{"the server web1, reached directly at 203.0.113.10 port 2222,", "operator profile"}, test.want...) {
					if !strings.Contains(e.Cause, part) {
						t.Errorf("%s: got the cause %q, want %q in it", what, e.Cause, part)
					}
				}
				if strings.Contains(e.Cause, `"none"`) || strings.Count(e.Cause, "the identity file ")+strings.Count(e.Cause, "the certificate file ") != len(test.want) {
					t.Errorf("%s: got the cause %q, want exactly the entries %q", what, e.Cause, test.want)
				}
				// The two remedies.
				if len(e.Next) != 2 || !strings.Contains(e.Next[0].Action, "remove the entry from the SSH configuration of the operator") || !strings.Contains(e.Next[1].Action, "--ssh-profile isolated") {
					t.Errorf("%s: got the next actions %+v, want the removal of the entry and the isolated profile", what, e.Next)
				}
			}
			err := f.dialer.CheckIdentity(context.Background(), "web1")
			check("CheckIdentity", err)
			if test.golden {
				goldenError(t, "conflict_"+test.name, structured(t, err), key, keysPlaceholder+"/deploy key 100%")
			}
			results := f.dialer.ConnectAll(context.Background(), []Target{{Server: "web1"}, {Server: "web2"}})
			check("ConnectAll", results[0].Err)
			if results[0].Connection != nil || results[0].Attempts != 0 {
				t.Errorf("ConnectAll for web1: got a connection: %t, and %d attempts, want none and 0", results[0].Connection != nil, results[0].Attempts)
			}
			if results[1].Err != nil || results[1].Connection == nil {
				t.Fatalf("ConnectAll for web2: got the error %v, want a connection", results[1].Err)
			}
			f.note(results[1].Connection)
			// No connection to the server is attempted: the client only
			// prints its effective configuration for it. For the server
			// without an identity it prints the configuration as well,
			// because a connection with the operator profile is given the
			// global known hosts files that the configuration names.
			for _, start := range f.withGenerated() {
				to := start.Args[len(start.Args)-1]
				if resolves := slices.Contains(start.Args, "-G"); to == "203.0.113.10" && !resolves {
					t.Errorf("start %q: want the effective configuration for web1 and nothing else for it", start.Args)
				}
			}
			f.mu.Lock()
			defer f.mu.Unlock()
			if len(f.retries) != 0 {
				t.Errorf("retries: got %d, want none", len(f.retries))
			}
		})
	}

	accepted := []struct {
		name     string
		identity string
		added    string
	}{
		{name: "nothing_added", identity: key},
		{name: "entry_that_names_no_file", identity: key, added: "identityfile none\nidentityfile NONE\ncertificatefile none\n"},
		{name: "same_file_in_the_home_directory", identity: key, added: "identityfile ~/keys/deploy key 100%%\n"},
		{name: "same_file_with_the_token_of_the_home_directory", identity: key, added: "identityfile %d/keys/deploy key 100%%\n"},
		{name: "same_file_by_its_absolute_path", identity: "~/keys/deploy key 100%", added: "identityfile " + strings.ReplaceAll(key, "%", "%%") + "\n"},
	}
	for _, test := range accepted {
		t.Run(test.name, func(t *testing.T) {
			f := newFake(t, behaviour{Effective: effectiveOutput{Added: test.added}}, Settings{Profile: ProfileOperator}, servers(test.identity), sources{home: home})
			if err := f.dialer.CheckIdentity(context.Background(), "web1"); err != nil {
				t.Errorf("CheckIdentity: got the error %v, want none", err)
			}
			f.connect("web1")
			if got := len(f.opening()); got != 1 {
				t.Errorf("starts of the client that open a connection: got %d, want 1", got)
			}
		})
	}

	// The isolated profile reads no other configuration file, so nothing
	// can add an identity and nothing is resolved.
	t.Run("isolated_profile", func(t *testing.T) {
		f := newFake(t, behaviour{Effective: effectiveOutput{Added: "identityfile ~/.ssh/other\n"}}, Settings{Profile: ProfileIsolated}, servers(key), sources{home: home})
		if err := f.dialer.CheckIdentity(context.Background(), "web1"); err != nil {
			t.Errorf("CheckIdentity: got the error %v, want none", err)
		}
		f.connect("web1")
		for _, start := range f.withGenerated() {
			if slices.Contains(start.Args, "-G") {
				t.Errorf("start %q: got a start that prints the effective configuration, want none with the isolated profile", start.Args)
			}
		}
	})

	t.Run("command_line", func(t *testing.T) {
		for _, interactive := range []bool{false, true} {
			f := newFake(t, behaviour{}, Settings{Profile: ProfileOperator, Interactive: interactive}, servers(key), sources{home: home})
			if err := f.dialer.CheckIdentity(context.Background(), "web1"); err != nil {
				t.Fatalf("CheckIdentity: got the error %v, want none", err)
			}
			got := f.withGenerated()
			if len(got) != 1 {
				t.Fatalf("starts of the client: got %d, want 1", len(got))
			}
			name := "effective_without_terminal"
			if interactive {
				name = "effective_with_terminal"
			}
			goldenArguments(t, name, f, got[0].Args)
			want := append([]string{"-G", "-F", generatedFile(t, f, got[0].Args)}, wantCommandLine(interactive)...)
			want = append(want, "--", "203.0.113.10")
			if !slices.Equal(got[0].Args, want) {
				t.Errorf("arguments: got %q, want %q", got[0].Args, want)
			}
			if !recordedIn(t, got[0].Dir, f.runtime.Path()) {
				t.Errorf("working directory of the client: got %s, want the runtime directory %s", got[0].Dir, f.runtime.Path())
			}
			// The agent of the operator and the terminal are not passed.
			wantEnv := []string{"PATH=" + f.directory, "HOME=/home/operator", "USER=operator", "LOGNAME=operator"}
			if !slices.Equal(got[0].Env, wantEnv) {
				t.Errorf("environment of the client: got %q, want %q", got[0].Env, wantEnv)
			}
		}
	})
}

// Spec: HST-020
func TestCheckIdentity_EffectiveConfigurationNotRead(t *testing.T) {
	key := keyFile(t)
	servers := []Server{{Name: "web1", Host: "203.0.113.10", User: "deploy", IdentityFile: key}}
	tests := []struct {
		name      string
		effective effectiveOutput
		want      string
	}{
		{name: "configuration_not_accepted", effective: effectiveOutput{Log: effectiveLog, Status: 255}, want: "Bad configuration option"},
		{name: "output_without_the_identity_file", effective: effectiveOutput{Output: "host 203.0.113.10\nidentityfile ~/.ssh/other\n"}, want: "does not name the identity file"},
		{name: "no_output", effective: effectiveOutput{Output: "\n"}, want: "does not name the identity file"},
		{name: "no_answer", effective: effectiveOutput{Hang: true}, want: "within 200ms"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			f := newFake(t, behaviour{Effective: test.effective}, Settings{Profile: ProfileOperator}, servers)
			// Only the case without an answer waits for the limit; the others
			// get a limit that a loaded machine never reaches.
			f.dialer.resolveLimit = 30 * time.Second
			if test.effective.Hang {
				f.dialer.resolveLimit = 200 * time.Millisecond
			}
			connection, err := f.dialer.Connect(context.Background(), Target{Server: "web1"})
			if connection != nil {
				f.note(connection)
				t.Fatalf("Connect: got a connection, want none")
			}
			// Without the effective configuration nothing is known about
			// further identities, and no connection is attempted.
			e := structured(t, err)
			if e.Class != exit.Refused || e.Code != exit.SSHUnclassified || e.Scope.Server != "web1" || e.Observed != notStarted {
				t.Errorf("error: got the class %d, the code %s, the server %q and the observed state %q, want %d, %s, web1 and %q", e.Class, e.Code, e.Scope.Server, e.Observed, exit.Refused, exit.SSHUnclassified, notStarted)
			}
			if !strings.Contains(e.Cause, test.want) {
				t.Errorf("cause: got %q, want %q in it", e.Cause, test.want)
			}
			if got := len(f.opening()); got != 0 {
				t.Errorf("starts of the client that open a connection: got %d, want none", got)
			}
		})
	}

	t.Run("ended_by_the_caller", func(t *testing.T) {
		f := newFake(t, behaviour{Effective: effectiveOutput{Hang: true}}, Settings{Profile: ProfileOperator}, servers)
		ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		defer cancel()
		err := f.dialer.CheckIdentity(ctx, "web1")
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("CheckIdentity: got the error %v, want one that wraps the error of the context", err)
		}
	})

	t.Run("closed_dialer", func(t *testing.T) {
		f := newFake(t, behaviour{}, Settings{Profile: ProfileOperator}, servers)
		if err := f.dialer.Close(context.Background()); err != nil {
			t.Fatalf("Close: got the error %v, want none", err)
		}
		if err := f.dialer.CheckIdentity(context.Background(), "web1"); !errors.Is(err, ErrDialerClosed) {
			t.Errorf("CheckIdentity: got the error %v, want %v", err, ErrDialerClosed)
		}
	})
}

// Spec: HST-020
func TestConnect_IdentityUnusable(t *testing.T) {
	tests := []struct {
		name        string
		log         string
		interactive bool
		agent       bool
		// want holds texts of the cause.
		want []string
	}{
		{
			name: "open_modes",
			log:  keyAcceptedLog + openModeLog,
			want: []string{"the file has the modes 0644, which give access to other accounts"},
		},
		{
			name: "file_that_the_account_may_not_read",
			log:  keyTriedLog + unreadableLog,
			want: []string{"the account that runs starshift may not read the file"},
		},
		{
			name: "folder_that_the_account_may_not_search",
			log:  keyTriedLog + notSearchLog,
			want: []string{"the account that runs starshift may not read the file"},
		},
		{
			name: "no_private_key",
			log:  keyTriedLog + noKeyLog,
			want: []string{`the client could not load a private key from the file: "error in libcrypto"`},
		},
		{
			name: "no_private_key_beside_a_public_key",
			log:  keyAcceptedLog + "Load key \"/keys/deploy\": invalid format\r\n",
			want: []string{`the client could not load a private key from the file: "invalid format"`},
		},
		{
			name: "passphrase_without_terminal",
			log:  keyAcceptedLog,
			want: []string{"the private key needs a passphrase, and the client asks no question"},
		},
		{
			name: "passphrase_of_a_key_without_a_public_part",
			log:  keyTriedLog,
			want: []string{"the private key needs a passphrase, and the client asks no question"},
		},
		{
			name:        "passphrase_not_given_at_a_terminal",
			log:         keyAcceptedLog,
			interactive: true,
			want:        []string{"the private key needs a passphrase, and none that opens the key was given"},
		},
		{
			name:  "passphrase_and_an_agent_without_the_key",
			log:   keyAcceptedLog,
			agent: true,
			want:  []string{"the private key needs a passphrase", "the SSH agent of the operator did not hold the key either"},
		},
		{
			name: "file_removed_after_the_check",
			log:  keyTriedLog + notFoundLog,
			want: []string{`the client did not find the file: "No such file or directory"`},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			key := keyFile(t)
			servers := []Server{{Name: "web1", Host: "203.0.113.10", User: "deploy", IdentityFile: key}}
			var causes []string
			for _, profile := range []Profile{ProfileOperator, ProfileIsolated} {
				log := authenticatingLog + test.log + noMethodLog
				f := newFake(t, behaviour{Attempts: []attempt{{Log: log, Status: 255}}}, Settings{Profile: profile, Interactive: test.interactive}, servers)
				results := f.dialer.ConnectAll(context.Background(), []Target{{Server: "web1", Agent: test.agent}})
				if results[0].Connection != nil {
					f.note(results[0].Connection)
					t.Fatalf("%s profile: got a connection, want none", profile)
				}
				e := structured(t, results[0].Err)
				if e.Class != exit.Refused || e.Code != exit.SSHIdentityUnusable || e.Scope.Server != "web1" || e.Observed != observedIdentity {
					t.Errorf("%s profile: got the class %d, the code %s, the server %q and the observed state %q, want %d, %s, web1 and %q", profile, e.Class, e.Code, e.Scope.Server, e.Observed, exit.Refused, exit.SSHIdentityUnusable, observedIdentity)
				}
				// The hop, the values of the connection, the profile and the
				// file are in the sentence of the cause.
				for _, part := range append([]string{"the server web1, reached directly at 203.0.113.10 port 22,", profile.String() + " profile", fmt.Sprintf("%q", key), "servers.web1.identity.file"}, test.want...) {
					if !strings.Contains(e.Cause, part) {
						t.Errorf("%s profile: got the cause %q, want %q in it", profile, e.Cause, part)
					}
				}
				// Never retried.
				f.mu.Lock()
				retries, waits := len(f.retries), len(f.waits)
				f.mu.Unlock()
				if got := len(f.opening()); got != 1 || results[0].Attempts != 1 || retries != 0 || waits != 0 {
					t.Errorf("%s profile: got %d starts that open a connection, %d attempts, %d retries and %d waits, want 1, 1, 0 and 0", profile, got, results[0].Attempts, retries, waits)
				}
				causes = append(causes, strings.ReplaceAll(e.Cause, profile.String()+" profile", "profile"))
				if profile == ProfileIsolated {
					goldenError(t, "unusable_"+test.name, e, key, keysPlaceholder+"/deploy")
				}
			}
			if causes[0] != causes[1] {
				t.Errorf("causes of the two profiles: got %q and %q, want the same but for the profile", causes[0], causes[1])
			}
		})
	}

	// A failure of the authentication that does not come from the identity
	// file keeps its own code.
	others := []struct {
		name     string
		log      string
		identity bool
	}{
		{name: "key_that_the_server_does_not_accept", log: keyOfferedLog + continueLog, identity: true},
		{name: "signature_that_the_server_does_not_accept", log: keyAcceptedLog + continueLog, identity: true},
		{name: "no_key_offered", log: "", identity: true},
		{name: "key_of_an_agent_that_does_not_sign", log: keyAcceptedLog},
		{name: "default_key_file_that_is_not_loaded", log: keyTriedLog + noKeyLog},
	}
	for _, test := range others {
		t.Run(test.name, func(t *testing.T) {
			servers := exampleServers(1)
			if test.identity {
				servers[0].IdentityFile = keyFile(t)
			}
			log := authenticatingLog + test.log + noMethodLog
			f := newFake(t, behaviour{Attempts: []attempt{{Log: log, Status: 255}}}, Settings{Profile: ProfileOperator}, servers)
			connection, err := f.dialer.Connect(context.Background(), Target{Server: "web1"})
			if connection != nil {
				f.note(connection)
				t.Fatalf("Connect: got a connection, want none")
			}
			if e := structured(t, err); e.Code != exit.SSHAuthentication || e.Class != exit.Refused {
				t.Errorf("error: got the code %s and the class %d, want %s and %d", e.Code, e.Class, exit.SSHAuthentication, exit.Refused)
			}
		})
	}
}

// Spec: HST-020
func TestParseEffective(t *testing.T) {
	// A part of what OpenSSH 10.2 printed for a server with an identity
	// file and a configuration file that adds entries.
	const output = "host 203.0.113.10\n" +
		"user deploy\n" +
		"hostname 203.0.113.10\n" +
		"port 2222\n" +
		"batchmode yes\n" +
		"identitiesonly yes\n" +
		"xauthlocation /usr/bin/xauth\n" +
		"identityfile ~/keys/deploy key 100%%\n" +
		"identityfile ~/.ssh/other\n" +
		"identityfile /keys/with space/k 100%%\n" +
		"identityfile none\n" +
		"identityfile %d/.ssh/tok_%h\n" +
		"canonicaldomains none\n" +
		"certificatefile ~/.ssh/other-cert.pub\n" +
		"knownhostscommand /usr/local/bin/host-keys \"quoted argument\" %H\n" +
		"globalknownhostsfile /system/ssh_known_hosts /system/ssh_known_hosts2\n" +
		"userknownhostsfile /home/operator/.ssh/known_hosts /home/operator/keys of web/known_hosts\n" +
		"canonicalizePermittedcnames none\n" +
		"ipqos ef cs0\n"
	got := parseEffective(output)
	// The values of the settings that list known hosts files are kept as
	// the client prints them, each line as one value.
	if want := []string{"/home/operator/.ssh/known_hosts /home/operator/keys of web/known_hosts"}; !slices.Equal(got.userKnownHosts, want) {
		t.Errorf("known hosts files of the user: got %q, want %q", got.userKnownHosts, want)
	}
	if want := []string{"/system/ssh_known_hosts /system/ssh_known_hosts2"}; !slices.Equal(got.globalKnownHosts, want) {
		t.Errorf("global known hosts files: got %q, want %q", got.globalKnownHosts, want)
	}
	if !got.knownHostsCommand {
		t.Errorf("program for known host keys: got none, want the one that the output names")
	}
	wantFiles := []string{"~/keys/deploy key 100%%", "~/.ssh/other", "/keys/with space/k 100%%", "none", "%d/.ssh/tok_%h"}
	if !slices.Equal(got.identityFiles, wantFiles) {
		t.Errorf("identity files: got %q, want %q", got.identityFiles, wantFiles)
	}
	if want := []string{"~/.ssh/other-cert.pub"}; !slices.Equal(got.certificateFiles, want) {
		t.Errorf("certificate files: got %q, want %q", got.certificateFiles, want)
	}
	if got.hostName != "203.0.113.10" || got.port != "2222" {
		t.Errorf("address and port: got %q and %q, want 203.0.113.10 and 2222", got.hostName, got.port)
	}
	if !got.holds("~/keys/deploy key 100%") || got.holds("~/keys/deploy") {
		t.Errorf("holds: got %t for the identity file and %t for another, want true and false", got.holds("~/keys/deploy key 100%"), got.holds("~/keys/deploy"))
	}
	added := got.added("~/keys/deploy key 100%", "/home/operator")
	want := []addedEntry{{value: "~/.ssh/other"}, {value: "/keys/with space/k 100%%"}, {value: "%d/.ssh/tok_%h"}, {certificate: true, value: "~/.ssh/other-cert.pub"}}
	if !slices.Equal(added, want) {
		t.Errorf("added entries: got %+v, want %+v", added, want)
	}

	t.Run("values_that_are_not_read", func(t *testing.T) {
		for _, text := range []string{
			"", "identityfile", "identityfile \n", "hostname -oProxyCommand=id\nport 0\nport 70000\nport x\n", "IdentityFiles /keys/a\n", " identityfile /keys/a\n",
			"userknownhostsfile\nglobalknownhostsfile \nknownhostscommand\n", "knownhostscommand none\nknownhostscommand NONE\n", "userknownhostsfiles /a\nhashknownhosts yes\n",
		} {
			got := parseEffective(text)
			if len(got.identityFiles) != 0 || len(got.certificateFiles) != 0 || got.hostName != "" || got.port != "" || len(got.userKnownHosts) != 0 || len(got.globalKnownHosts) != 0 || got.knownHostsCommand {
				t.Errorf("parseEffective(%q): got %+v, want nothing read", text, got)
			}
		}
	})

	// A keyword is read in any case, and every line of a setting is kept:
	// nothing that could name a trust source is passed over.
	t.Run("settings_of_the_known_host_keys", func(t *testing.T) {
		got := parseEffective("UserKnownHostsFile /a\nuserknownhostsfile none\nGLOBALKNOWNHOSTSFILE /b /c\nknownhostscommand none\nKnownHostsCommand /bin/program\n")
		if !slices.Equal(got.userKnownHosts, []string{"/a", "none"}) || !slices.Equal(got.globalKnownHosts, []string{"/b /c"}) || !got.knownHostsCommand {
			t.Errorf("parseEffective: got %+v, want the two values of the files of the user, the value of the global files and a program", got)
		}
	})

	t.Run("paths_of_entries", func(t *testing.T) {
		tests := []struct {
			entry string
			home  string
			want  string
			known bool
		}{
			{entry: "/keys/deploy", home: "/home/operator", want: "/keys/deploy", known: true},
			{entry: "~/keys/deploy", home: "/home/operator", want: "/home/operator/keys/deploy", known: true},
			{entry: "~/keys/deploy", home: "/home/operator/", want: "/home/operator/keys/deploy", known: true},
			{entry: "%d/keys/100%%", home: "/home/operator", want: "/home/operator/keys/100%", known: true},
			// A path is compared as it is written.
			{entry: "/keys/../keys/deploy", home: "/home/operator", want: "/keys/../keys/deploy", known: true},
			{entry: "~/keys/deploy", home: ""},
			{entry: "%d/keys/deploy", home: ""},
			{entry: "/keys/%h", home: "/home/operator"},
			{entry: "/keys/deploy%", home: "/home/operator"},
			{entry: "keys/deploy", home: "/home/operator"},
			{entry: "~other/keys/deploy", home: "/home/operator"},
			{entry: "", home: "/home/operator"},
		}
		for _, test := range tests {
			got, known := entryPath(test.entry, test.home)
			if got != test.want || known != test.known {
				t.Errorf("entryPath(%q, %q): got %q and %t, want %q and %t", test.entry, test.home, got, known, test.want, test.known)
			}
		}
	})
}

// Spec: HST-020
func TestCheckIdentity_HomeDirectoryNotKnown(t *testing.T) {
	servers := []Server{{Name: "web1", Host: "203.0.113.10", User: "deploy", IdentityFile: "~/keys/deploy"}}
	// A value that is no absolute path names no home directory.
	for _, home := range []string{"", "home/operator", "~"} {
		for _, profile := range []Profile{ProfileOperator, ProfileIsolated} {
			f := newFake(t, behaviour{}, Settings{Profile: profile}, servers, sources{home: home})
			if f.dialer.home != "" {
				t.Errorf("home directory %q: got %q in the dialer, want none", home, f.dialer.home)
			}
			// The file cannot be looked at, so the client is started and
			// states what it finds.
			if err := f.dialer.CheckIdentity(context.Background(), "web1"); err != nil {
				t.Errorf("home directory %q, %s profile: CheckIdentity: got the error %v, want none", home, profile, err)
			}
			f.connect("web1")
		}
	}

	t.Run("file_that_the_client_does_not_find", func(t *testing.T) {
		log := authenticatingLog + keyTriedLog + notFoundLog + noMethodLog
		f := newFake(t, behaviour{Attempts: []attempt{{Log: log, Status: 255}}}, Settings{Profile: ProfileIsolated}, servers)
		connection, err := f.dialer.Connect(context.Background(), Target{Server: "web1"})
		if connection != nil {
			f.note(connection)
			t.Fatalf("Connect: got a connection, want none")
		}
		if e := structured(t, err); e.Code != exit.SSHIdentityUnusable || !strings.Contains(e.Cause, `"~/keys/deploy"`) {
			t.Errorf("error: got the code %s and the cause %q, want %s and the path of the configuration", e.Code, e.Cause, exit.SSHIdentityUnusable)
		}
	})

	// Without the home directory, an entry of another file with another
	// spelling cannot be told to be the same file.
	t.Run("same_file_in_another_spelling", func(t *testing.T) {
		added := "identityfile /home/operator/keys/deploy\n"
		f := newFake(t, behaviour{Effective: effectiveOutput{Added: added}}, Settings{Profile: ProfileOperator}, servers)
		e := structured(t, f.dialer.CheckIdentity(context.Background(), "web1"))
		if e.Code != exit.SSHIdentityConflict || !strings.Contains(e.Cause, `the identity file "/home/operator/keys/deploy"`) {
			t.Errorf("error: got the code %s and the cause %q, want %s and the entry", e.Code, e.Cause, exit.SSHIdentityConflict)
		}
	})
}
