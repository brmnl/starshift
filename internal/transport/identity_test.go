package transport

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/exit"
)

// Spec: HST-019
func TestConfiguration_PublicKeyOnly(t *testing.T) {
	servers := []Server{
		{Name: "web1", Host: "203.0.113.10", User: "deploy", Port: 2222, IdentityFile: keyFile(t)},
		{Name: "db1", Host: "db1.example.com", User: "admin"},
	}
	for _, profile := range []Profile{ProfileOperator, ProfileIsolated} {
		for _, interactive := range []bool{false, true} {
			name := profile.String() + "_without_terminal"
			if interactive {
				name = profile.String() + "_with_terminal"
			}
			t.Run(name, func(t *testing.T) {
				settings := Settings{Profile: profile, Interactive: interactive, UserConfiguration: true}
				directives := parsed(t, settings, servers)
				enforced, _ := section(directives, directive{"Host", []string{"*"}})

				// The section for every host is read first, so no other
				// configuration can add a method or switch public keys off.
				want := map[string]string{
					"PreferredAuthentications":     "publickey",
					"PubkeyAuthentication":         "yes",
					"PasswordAuthentication":       "no",
					"KbdInteractiveAuthentication": "no",
					"GSSAPIAuthentication":         "no",
					"HostbasedAuthentication":      "no",
				}
				for keyword, wanted := range want {
					if got := value(enforced, keyword); got != wanted {
						t.Errorf("%s for every host: got %q, want %q", keyword, got, wanted)
					}
				}
				// Without a terminal the client asks nothing, so an
				// authentication that needs an answer fails at once. With a
				// terminal the questions of the client reach it.
				if got := value(enforced, "BatchMode"); (got == "yes") == interactive || (got != "" && got != "yes") {
					t.Errorf("BatchMode: got %q with interactive %t, want yes exactly without a terminal", got, interactive)
				}
				for _, d := range directives {
					keyword := strings.ToLower(d.keyword)
					if strings.Contains(keyword, "password") && !slices.Equal(d.arguments, []string{"no"}) {
						t.Errorf("generated file: got %v, want no setting that carries or permits a password", d)
					}
				}

				// Every command line repeats the method.
				f := newFake(t, behaviour{}, settings, servers)
				connection := f.connect("web1")
				session, err := connection.Start(context.Background(), remoteCommand(t))
				if err != nil {
					t.Fatalf("Start: got the error %v, want none", err)
				}
				if err := session.Stdin().Close(); err != nil {
					t.Fatalf("closing the input of the session: %v", err)
				}
				if err := session.Wait(); err != nil {
					t.Fatalf("Wait: got the error %v, want none", err)
				}
				if err := session.Close(); err != nil {
					t.Fatalf("Close of the session: got the error %v, want none", err)
				}
				f.behave(behaviour{Attempts: []attempt{{Log: noKeyTypeLog, Status: 255}}})
				if _, err := f.dialer.FetchHostKeys(context.Background(), "web1"); err == nil {
					t.Fatalf("FetchHostKeys: got no error, want one from a server without a key")
				}
				checked := 0
				for _, start := range starts(t, f.directory) {
					if slices.Contains(start.Args, "-O") || slices.Contains(start.Args, "-V") {
						continue
					}
					checked++
					for _, option := range []string{"PreferredAuthentications=publickey", "PubkeyAuthentication=yes"} {
						if !slices.Contains(start.Args, option) {
							t.Errorf("start %q: got no option %s", start.Args, option)
						}
					}
					if slices.Contains(start.Args, "BatchMode=yes") == interactive {
						t.Errorf("start %q: got BatchMode=yes with interactive %t, want it exactly without a terminal", start.Args, interactive)
					}
					// No variable carries a password or names a program
					// that answers the questions of the client.
					for _, variable := range start.Env {
						name, _, _ := strings.Cut(variable, "=")
						if !slices.Contains([]string{"PATH", "HOME", "USER", "LOGNAME"}, name) {
							t.Errorf("start %q: got the variable %s, want PATH, HOME, USER and LOGNAME only", start.Args, name)
						}
					}
				}
				// With the operator profile the client prints its effective
				// configuration before the connection is opened.
				wantStarts := 5
				if profile == ProfileOperator {
					wantStarts = 6
				}
				if checked != wantStarts {
					t.Errorf("starts with the generated file: got %d, want %d: the master, the session, three fetches and, with the operator profile, the effective configuration", checked, wantStarts)
				}
			})
		}
	}
}

// Spec: HST-019
func TestNewConfiguration_PrivateKeyInAValue(t *testing.T) {
	valid := Server{Name: "web1", Host: "203.0.113.10", User: "deploy", IdentityFile: "/keys/deploy"}
	firstLines := []string{
		"-----BEGIN OPENSSH PRIVATE KEY-----",
		"-----BEGIN RSA PRIVATE KEY-----",
		"-----BEGIN EC PRIVATE KEY-----",
		"-----BEGIN PRIVATE KEY-----",
		"-----BEGIN ENCRYPTED PRIVATE KEY-----",
	}
	tests := []struct {
		name   string
		change func(s *Server, key string)
		key    string
	}{
		{name: "identity_file", change: func(s *Server, key string) { s.IdentityFile = key + "\nb3BlbnNzaC1rZXktdjEAAAAA" }, key: "identity.file"},
		{name: "identity_file_that_is_a_path", change: func(s *Server, key string) { s.IdentityFile = "/keys/" + key }, key: "identity.file"},
		{name: "identity_file_in_the_home_directory", change: func(s *Server, key string) { s.IdentityFile = "~/" + key }, key: "identity.file"},
		{name: "host", change: func(s *Server, key string) { s.Host = key }, key: "host"},
		{name: "user", change: func(s *Server, key string) { s.User = key }, key: "user"},
	}
	for _, test := range tests {
		for _, line := range firstLines {
			t.Run(test.name+"/"+strings.ReplaceAll(strings.Trim(line, "-"), " ", "_"), func(t *testing.T) {
				server := valid
				test.change(&server, line)
				for _, profile := range []Profile{ProfileOperator, ProfileIsolated} {
					configuration, err := NewConfiguration(Settings{Profile: profile}, []Server{server})
					if configuration != nil {
						t.Errorf("%s profile: got a configuration, want none", profile)
					}
					e := structured(t, err)
					if e.Class != exit.InvalidConfiguration || e.Code != exit.ConfigInvalid || !strings.Contains(e.Message, "servers.web1."+test.key) {
						t.Errorf("%s profile: got %+v, want the class %d, the code %s and the key %s", profile, e, exit.InvalidConfiguration, exit.ConfigInvalid, test.key)
					}
					if !strings.Contains(e.Cause, "private key") {
						t.Errorf("%s profile: got the cause %q, want that the value holds a private key", profile, e.Cause)
					}
					// The message does not repeat the value.
					for _, text := range []string{e.Message, e.Cause, e.Observed, e.Next[0].Action} {
						if strings.Contains(text, "BEGIN") || strings.Contains(text, "b3Blbn") {
							t.Errorf("%s profile: got %q, want no part of the value repeated", profile, text)
						}
					}
				}
			})
		}
	}

	t.Run("values_that_hold_no_private_key", func(t *testing.T) {
		for _, path := range []string{"/keys/BEGIN", "/keys/-----BEGIN CERTIFICATE-----", "/keys/PRIVATE KEY-----", "/keys/-----BEGIN \n PRIVATE KEY-----x"} {
			if holdsPrivateKey(path) {
				t.Errorf("holdsPrivateKey(%q): got true, want false", path)
			}
		}
	})
}

// Spec: HST-020
func TestConfiguration_Identity(t *testing.T) {
	without := Server{Name: "web1", Host: "203.0.113.10", User: "deploy"}
	tests := []struct {
		name     string
		profile  Profile
		identity string
		// want holds the identity settings of the section of the server.
		want []directive
	}{
		{
			name:     "operator_with_identity",
			profile:  ProfileOperator,
			identity: "/home/operator/.ssh/deploy",
			want:     []directive{{"IdentityFile", []string{"/home/operator/.ssh/deploy"}}, {"IdentitiesOnly", []string{"yes"}}},
		},
		{
			name:     "isolated_with_identity",
			profile:  ProfileIsolated,
			identity: "/home/operator/.ssh/deploy",
			want:     []directive{{"IdentityFile", []string{"/home/operator/.ssh/deploy"}}, {"IdentitiesOnly", []string{"yes"}}},
		},
		{
			// OpenSSH takes a space, a path separator and "%" of the path
			// literally: the file doubles every "%".
			name:     "identity_with_characters_that_are_taken_literally",
			profile:  ProfileOperator,
			identity: "~/keys/deploy key 100%",
			want:     []directive{{"IdentityFile", []string{"~/keys/deploy key 100%%"}}, {"IdentitiesOnly", []string{"yes"}}},
		},
		{
			// What OpenSSH of the operator offers: nothing is set.
			name:    "operator_without_identity",
			profile: ProfileOperator,
		},
		{
			// The agent only: the default key files are not used.
			name:    "isolated_without_identity",
			profile: ProfileIsolated,
			want:    []directive{{"IdentityFile", []string{"none"}}},
		},
	}
	identitySettings := []string{"identityfile", "identitiesonly", "certificatefile", "identityagent", "addkeystoagent", "pkcs11provider", "securitykeyprovider"}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			server := without
			server.IdentityFile = test.identity
			directives := parsed(t, Settings{Profile: test.profile, UserConfiguration: true}, []Server{server})
			lines, found := section(directives, directive{"Host", []string{"203.0.113.10"}})
			if !found {
				t.Fatalf("generated file: got no section for the server")
			}
			var got []directive
			for _, d := range lines {
				if slices.Contains(identitySettings, strings.ToLower(d.keyword)) {
					got = append(got, d)
				}
			}
			// With an identity the one file is named and no other identity
			// is offered; the certificate beside the file is left to
			// OpenSSH, which names no certificate file for it.
			if !sameDirectives(got, test.want) {
				t.Errorf("identity settings of the server: got %v, want %v", got, test.want)
			}
			// No other part of the file names an identity.
			for _, d := range directives {
				if slices.Contains(identitySettings, strings.ToLower(d.keyword)) && !slices.ContainsFunc(lines, func(l directive) bool { return l.keyword == d.keyword && slices.Equal(l.arguments, d.arguments) }) {
					t.Errorf("generated file: got %v outside the section of the server", d)
				}
			}
		})
	}

	t.Run("invalid_paths", func(t *testing.T) {
		for _, path := range []string{"keys/deploy", "./keys/deploy", "deploy", "~operator/.ssh/deploy"} {
			server := without
			server.IdentityFile = path
			_, err := NewConfiguration(Settings{Profile: ProfileOperator}, []Server{server})
			e := structured(t, err)
			if e.Class != exit.InvalidConfiguration || !strings.Contains(e.Cause, "absolute path or begins with '~/'") {
				t.Errorf("identity file %q: got %+v, want the class %d and the rule that the path is absolute or begins with '~/'", path, e, exit.InvalidConfiguration)
			}
		}
	})

	// Whether the agent of the operator reaches the client is decided by
	// the caller for each connection, with and without an identity file.
	t.Run("agent_is_the_decision_of_the_caller", func(t *testing.T) {
		servers := []Server{
			{Name: "web1", Host: "203.0.113.10", User: "deploy", IdentityFile: keyFile(t)},
			{Name: "web2", Host: "203.0.113.11", User: "deploy"},
		}
		for _, server := range servers {
			for _, agent := range []bool{false, true} {
				f := newFake(t, behaviour{}, Settings{Profile: ProfileIsolated}, servers)
				connection, err := f.dialer.Connect(context.Background(), Target{Server: server.Name, Agent: agent})
				if err != nil {
					t.Fatalf("Connect: got the error %v, want none", err)
				}
				f.note(connection)
				opened := f.opening()
				if len(opened) != 1 {
					t.Fatalf("starts of the client that open a connection: got %d, want 1", len(opened))
				}
				if got := slices.Contains(opened[0].Env, "SSH_AUTH_SOCK=/run/user/1000/agent.sock"); got != agent {
					t.Errorf("server %s, agent %t: got SSH_AUTH_SOCK in the environment of the client: %t", server.Name, agent, got)
				}
			}
		}
	})
}
