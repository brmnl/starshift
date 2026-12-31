package cli

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/transport"
)

// Every command that contacts servers checks the prerequisite of that
// operation after its configuration was validated and before it contacts
// a server: a client that is missing or too old ends the command with
// exit class 4, and the message names the program, the version found,
// the version needed and the part of the operation that needs it.
//
// Case DST-018-2, for the commands that contact servers.
//
// Spec: DST-018
// Spec: DST-017
// Spec: HST-009
func TestPrerequisites_ClientOfACommandThatContactsServers(t *testing.T) {
	commandLines := [][]string{
		{"server", "trust", "--accept-new"},
		{"lock", "status"},
		{"releases"},
	}
	tests := []struct {
		name     string
		prepare  func(s *site)
		wantCode exit.Code
		want     []string
	}{
		{
			name:     "client_that_is_missing",
			prepare:  func(s *site) { s.withoutClient() },
			wantCode: exit.SSHClientMissing,
			want: []string{
				"the program ssh was not found",
				"install the OpenSSH client, version 8.9 or later",
				"; the command contacts servers, which needs the OpenSSH client\n",
			},
		},
		{
			name: "client_that_is_too_old",
			prepare: func(s *site) {
				s.behave(standInBehaviour{Version: "OpenSSH_8.4p1 Debian-5, OpenSSL 1.1.1n  15 Mar 2022\n"})
			},
			wantCode: exit.SSHClientUnsupported,
			want: []string{
				"the OpenSSH client is too old: version 8.4 was found, version 8.9 or later is needed",
				"/ssh\" reports OpenSSH 8.4; the command contacts servers, which needs the OpenSSH client\n",
			},
		},
	}
	for _, tt := range tests {
		for _, args := range commandLines {
			t.Run(tt.name+"/"+strings.Join(args, "_"), func(t *testing.T) {
				s := newSite(t, map[string]string{"starshift.yaml": oneServerConfiguration}, map[string]standInHost{addressWeb1: {Keys: offered(hostKey(t, 1))}})
				tt.prepare(s)
				got := s.run(invocation{args: args, env: isolated()})
				if got.class != exit.Refused || codeOf(got.err) != string(tt.wantCode) {
					t.Errorf("got the exit class %d and the code %q, want 4 and %q", got.class, codeOf(got.err), tt.wantCode)
				}
				for _, want := range tt.want {
					if !strings.Contains(got.stderr, want) {
						t.Errorf("standard error: got %q, want it to hold %q", got.stderr, want)
					}
				}
				if got.stdout != "" {
					t.Errorf("standard output: got %q, want no result", got.stdout)
				}
				// Nothing was changed: no server was contacted, and the
				// project has no file of starshift.
				if contacted := s.contacted(); len(contacted) != 0 {
					t.Errorf("servers contacted: got %q, want none", contacted)
				}
				if _, err := os.Lstat(filepath.Join(s.project, ".starshift")); !errors.Is(err, fs.ErrNotExist) {
					t.Errorf("folder of the project: got it (error %v), want nothing created", err)
				}
			})
		}
	}
}

// The prerequisites are checked after the configuration was validated: a
// configuration that is not valid ends the command with exit class 3,
// and the client is not looked for.
//
// Spec: DST-018
func TestPrerequisites_AfterTheValidation(t *testing.T) {
	for _, args := range [][]string{{"server", "trust", "--accept-new"}, {"lock", "status"}, {"releases"}} {
		t.Run(strings.Join(args, "_"), func(t *testing.T) {
			s := newSite(t, map[string]string{"starshift.yaml": brokenConfiguration}, nil)
			got := s.run(invocation{args: args, env: isolated()})
			if got.class != exit.InvalidConfiguration {
				t.Errorf("exit class: got %d, want 3 before a prerequisite is checked", got.class)
			}
			if strings.Contains(got.stderr, "ssh") {
				t.Errorf("standard error: got %q, want no word about the client", got.stderr)
			}
			if _, err := os.Lstat(filepath.Join(s.client, standInStartsFile)); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("starts of the client: got the file of its starts (error %v), want no start", err)
			}
		})
	}
}

// Only the prerequisites of the operation that is run are checked: a
// command that contacts servers needs the OpenSSH client and neither
// Docker nor Git. The search path of the site holds the client alone,
// and the command succeeds without a word about another program.
//
// Case DST-018-3, for a command that reads from servers.
//
// Spec: DST-018
// Spec: DST-017
func TestPrerequisites_OnlyThoseOfTheOperation(t *testing.T) {
	s := newSite(t, map[string]string{"starshift.yaml": oneServerConfiguration}, map[string]standInHost{addressWeb1: {Script: freeLocks()}})
	entries, err := os.ReadDir(s.client)
	if err != nil {
		t.Fatalf("list the search path of the site: got error %v, want none", err)
	}
	for _, entry := range entries {
		if entry.Name() == programDocker || entry.Name() == programGit {
			t.Fatalf("search path of the site: got the program %s, want the client alone", entry.Name())
		}
	}
	got := s.run(invocation{args: []string{"lock", "status"}, env: isolated()})
	if got.class != exit.Success {
		t.Fatalf("lock status without Docker and Git: got the exit class %d and standard error %q, want 0", got.class, got.stderr)
	}
	for _, word := range []string{"Docker", "docker", "Git", "git"} {
		if strings.Contains(got.stdout+got.stderr, word) {
			t.Errorf("output: got %q and %q, want no word about %s", got.stdout, got.stderr, word)
		}
	}
}

// The check looks at the parts of the operation that it is given, and
// at nothing else: for an operation without a part it starts no program.
//
// Spec: DST-018
func TestCheckPrerequisites(t *testing.T) {
	s := newSite(t, map[string]string{"starshift.yaml": oneServerConfiguration}, nil)
	environment := transport.NewEnvironment(func(name string) string { return s.env[name] })

	found, missing, err := checkPrerequisites(context.Background(), environment, operation{})
	if err != nil || len(missing) != 0 || found.client.Path != "" {
		t.Errorf("operation without a part: got %+v, the errors %v and the error %v, want nothing checked", found, missing, err)
	}
	if _, statErr := os.Lstat(filepath.Join(s.client, standInStartsFile)); !errors.Is(statErr, fs.ErrNotExist) {
		t.Errorf("starts of the client: got the file of its starts (error %v), want no start for an operation that contacts no server", statErr)
	}

	found, missing, err = checkPrerequisites(context.Background(), environment, operation{servers: true})
	if err != nil || len(missing) != 0 {
		t.Fatalf("operation that contacts servers: got the errors %v and the error %v, want none", missing, err)
	}
	if want := filepath.Join(s.client, clientProgram); found.client.Path != want || found.client.Version.String() != "9.9" {
		t.Errorf("client: got %+v, want %s with the version 9.9", found.client, want)
	}

	s.withoutClient()
	_, missing, err = checkPrerequisites(context.Background(), environment, operation{servers: true})
	if err != nil || len(missing) != 1 || missing[0].Code != exit.SSHClientMissing || missing[0].Class != exit.Refused {
		t.Fatalf("operation without its client: got the errors %v and the error %v, want the one error ssh.client_missing of the class 4", missing, err)
	}
	if !strings.HasSuffix(missing[0].Cause, "; "+neededForServers) {
		t.Errorf("cause: got %q, want the part of the operation that needs the program", missing[0].Cause)
	}

	// A check that the caller ended is no missing prerequisite.
	s.install(s.client, clientProgram)
	ended, cancel := context.WithCancel(context.Background())
	cancel()
	_, missing, err = checkPrerequisites(ended, environment, operation{servers: true})
	if !errors.Is(err, context.Canceled) || len(missing) != 0 {
		t.Errorf("check that was ended: got the errors %v and the error %v, want the error of the context alone", missing, err)
	}
}
