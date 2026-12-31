//go:build integration

package transport

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/exit"
)

// operatorSite creates a site with the operator profile whose client
// reads no file of the account that runs the tests and none of the
// machine. The generated file of the profile would include the SSH
// configuration of the operator and of the system; the client is given a
// copy that ends with the section of the test in their place. The section
// names the known hosts files of the user and the global ones, so that
// the client falls back to no file of the account, and the system-wide
// files of the trust sources are files of the test. The home directory of
// the site is the value of HOME of the client, a folder of the test: the
// client takes "~" and "%d" from the account, so no test uses them.
func (w *world) operatorSite(t *testing.T, addresses []address, section func(s *site) string) *site {
	t.Helper()
	s := w.build(t, surroundings{settings: Settings{Profile: ProfileOperator}, addresses: addresses, noProjectFile: true})
	text := section(s)
	for _, setting := range []string{"UserKnownHostsFile ", "GlobalKnownHostsFile "} {
		if !strings.Contains(text, setting) {
			t.Fatalf("section of the test: got none of %s, want both lists of known hosts files named, so that no file of the account is read", setting)
		}
	}
	// Every server has a generated file of its own.
	file := filepath.Join(t.TempDir(), "ssh_config")
	for _, server := range s.dialer.configuration.Servers() {
		own, _, found := strings.Cut(string(s.dialer.configuration.Content(server)), "\nMatch all\n")
		if !found {
			t.Fatalf("generated file of %s: got no section that includes the files of the operator, want one with the operator profile", server)
		}
		if err := os.WriteFile(FileOf(file, server), []byte(own+"\nMatch all\n"+text), 0o600); err != nil {
			t.Fatalf("writing the configuration file: %v", err)
		}
	}
	s.dialer.file = file
	s.dialer.trust.system = []string{filepath.Join(s.home, "system_known_hosts"), filepath.Join(s.home, "system_known_hosts2")}
	return s
}

// keep writes a file below the home directory of the site.
func (s *site) keep(name, content string) string {
	s.t.Helper()
	file := filepath.Join(s.home, name)
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		s.t.Fatalf("creating the folder of %s: %v", name, err)
	}
	if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
		s.t.Fatalf("writing %s: %v", name, err)
	}
	return file
}

// offer fetches the host keys of the server web1 of the site.
func (s *site) offer(ctx context.Context) HostKeyOffer {
	s.t.Helper()
	offer, err := s.dialer.FetchHostKeys(ctx, "web1")
	if err != nil {
		s.t.Fatalf("FetchHostKeys: got the error %v, want none", err)
	}
	return offer
}

// Spec: HST-010, HST-023, HST-026, HST-029, HST-031
func (w *world) testKnownHostsOfTheConfiguration(t *testing.T) {
	t.Parallel()
	key := w.hostKey(t)

	// The one file that holds the key of the server is a file that only
	// the configuration names: with a variable of the environment and
	// with tokens of the client in its path. The trust sources hold the
	// key under the path that the client states, and the client accepts
	// the key from that file.
	t.Run("file_of_the_user_with_the_key_of_the_server", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		_, addresses := w.relayed(t)
		s := w.operatorSite(t, addresses, func(*site) string {
			return "    UserKnownHostsFile ${HOME}/keys/known_%h_%p ${HOME}/keys/missing\n    GlobalKnownHostsFile none\n"
		})
		file := s.keep("keys/known_127.0.0.1_"+strconv.Itoa(addresses[0].port), "# keys\n"+recordLine(lookupName(addresses[0]), key, "")+"\n")
		before := names(t, filepath.Join(s.home, "keys"))

		keys, err := s.dialer.RecordedKeys(ctx, s.offer(ctx))
		want := []RecordedKey{{Type: key.Type(), Fingerprint: key.Fingerprint(), Source: "the file " + strconv.Quote(file), Line: 2}}
		if err != nil || !slices.Equal(keys, want) {
			t.Fatalf("RecordedKeys: got %+v and the error %v, want %+v and none", keys, err, want)
		}
		connection := s.connect(ctx)
		verified := VerifiedKey{PresentedKey: PresentedKey{Type: key.Type(), Fingerprint: key.Fingerprint()}, Source: want[0].Source, Line: 2}
		if got, ok := connection.HostKey(); !ok || got != verified {
			t.Errorf("HostKey: got %+v and %t, want the key in the same file and line, %+v", got, ok, verified)
		}
		// Nothing writes a file of the operator or of the project.
		if got := names(t, filepath.Join(s.home, "keys")); !slices.Equal(got, before) {
			t.Errorf("folder of the known hosts files: got %v, want %v as before", got, before)
		}
		if got := names(t, s.root); len(got) != 0 {
			t.Errorf("project root: got %v, want nothing written", got)
		}
	})

	// A key in that file that differs from the offered one: the trust
	// sources hold it, so the server is not new, and the client refuses
	// the connection for the same line.
	t.Run("file_of_the_user_with_another_key", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		_, addresses := w.relayed(t)
		s := w.operatorSite(t, addresses, func(*site) string {
			return "    UserKnownHostsFile ${HOME}/keys/known_hosts\n    GlobalKnownHostsFile none\n"
		})
		stale := newHostKey(t)
		file := s.keep("keys/known_hosts", recordLine(lookupName(addresses[0]), stale, "")+"\n")

		offer := s.offer(ctx)
		keys, err := s.dialer.RecordedKeys(ctx, offer)
		want := []RecordedKey{{Type: stale.Type(), Fingerprint: stale.Fingerprint(), Source: "the file " + strconv.Quote(file), Line: 1}}
		if err != nil || !slices.Equal(keys, want) || slices.ContainsFunc(offer.Keys, keys[0].Holds) {
			t.Fatalf("RecordedKeys: got %+v and the error %v, want the key of the file, which the server does not offer, and none", keys, err)
		}
		failed, _ := s.refused(ctx, exit.SSHHostKeyChanged)
		if !slices.Equal(failed.Recorded, want) {
			t.Errorf("recorded keys of the refused connection: got %+v, want %+v", failed.Recorded, want)
		}
	})

	// Case HST-023-8 with the real client: a global file of the
	// configuration of the operator is consulted for the decision, and a
	// connection is given it after the files of starshift, so that it
	// accepts a key that only this file holds, as the client of the
	// operator does.
	t.Run("global_file_of_the_configuration", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		_, addresses := w.relayed(t)
		s := w.operatorSite(t, addresses, func(s *site) string {
			return "    UserKnownHostsFile none\n    GlobalKnownHostsFile " + filepath.Join(s.home, "global_known_hosts") + "\n"
		})
		file := s.keep("global_known_hosts", recordLine(lookupName(addresses[0]), key, "")+"\n")

		keys, err := s.dialer.RecordedKeys(ctx, s.offer(ctx))
		want := []RecordedKey{{Type: key.Type(), Fingerprint: key.Fingerprint(), Source: "the file " + strconv.Quote(file), Line: 1}}
		if err != nil || !slices.Equal(keys, want) {
			t.Fatalf("RecordedKeys: got %+v and the error %v, want %+v and none", keys, err, want)
		}
		connection := s.connect(ctx)
		if got, ok := connection.HostKey(); !ok || got.Source != want[0].Source || got.Line != 1 {
			t.Errorf("HostKey: got %+v and %t, want the key in the global file of the configuration", got, ok)
		}
	})

	// A configuration that names global files of its own replaces the
	// system-wide files for the client, and so for a connection and for
	// the decision: a key that only a system-wide file holds is unknown.
	t.Run("system_wide_file_that_the_configuration_replaces", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		_, addresses := w.relayed(t)
		s := w.operatorSite(t, addresses, func(s *site) string {
			return "    UserKnownHostsFile none\n    GlobalKnownHostsFile " + filepath.Join(s.home, "global_known_hosts") + "\n"
		})
		s.keep("system_known_hosts2", recordLine(lookupName(addresses[0]), key, "")+"\n")

		keys, err := s.dialer.RecordedKeys(ctx, s.offer(ctx))
		if err != nil || len(keys) != 0 {
			t.Fatalf("RecordedKeys: got %+v and the error %v, want no key and none", keys, err)
		}
		_, _ = s.refused(ctx, exit.SSHHostKeyUnknown)
	})

	// The system-wide files are trust sources where the configuration
	// states the default of the client for its global files. The files of
	// the test stand for them: the option of the connection names them,
	// and the client reads no system-wide file of the machine.
	t.Run("system_wide_file", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		_, addresses := w.relayed(t)
		s := w.operatorSite(t, addresses, func(*site) string {
			return "    UserKnownHostsFile none\n    GlobalKnownHostsFile " + strings.Join(defaultGlobalKnownHosts(), " ") + "\n"
		})
		file := s.keep("system_known_hosts2", recordLine(lookupName(addresses[0]), key, "")+"\n")

		keys, err := s.dialer.RecordedKeys(ctx, s.offer(ctx))
		want := []RecordedKey{{Type: key.Type(), Fingerprint: key.Fingerprint(), Source: "the file " + strconv.Quote(file), Line: 1}}
		if err != nil || !slices.Equal(keys, want) {
			t.Fatalf("RecordedKeys: got %+v and the error %v, want %+v and none", keys, err, want)
		}
		connection := s.connect(ctx)
		if got, ok := connection.HostKey(); !ok || got.Source != want[0].Source || got.Line != 1 {
			t.Errorf("HostKey: got %+v and %t, want the key in the system-wide file of the test", got, ok)
		}
	})

	// What stands in the way of the decision, as the client states it:
	// a program for known host keys, a file that is a folder, and a path
	// that is no absolute path. The keys are still fetched, and the
	// program is not started for it.
	refusals := []struct {
		name    string
		section func(s *site) string
		prepare func(s *site)
		want    exit.Code
	}{
		{
			name: "program_for_known_host_keys",
			section: func(s *site) string {
				return "    UserKnownHostsFile none\n    GlobalKnownHostsFile none\n    KnownHostsCommand " + filepath.Join(s.home, "no-such-program") + " %H %t\n"
			},
			want: exit.TrustKnownHostsCommand,
		},
		{
			name: "file_that_is_a_folder",
			section: func(*site) string {
				return "    UserKnownHostsFile ${HOME}/keys\n    GlobalKnownHostsFile none\n"
			},
			prepare: func(s *site) { s.keep("keys/keep", "") },
			want:    exit.TrustSourceUnreadable,
		},
		{
			name: "relative_path",
			section: func(*site) string {
				return "    UserKnownHostsFile known_hosts_of_the_test\n    GlobalKnownHostsFile none\n"
			},
			want: exit.TrustSourceUnreadable,
		},
		{
			name: "path_with_a_space",
			section: func(*site) string {
				return "    UserKnownHostsFile \"${HOME}/my keys/known_hosts\"\n    GlobalKnownHostsFile none\n"
			},
			prepare: func(s *site) { s.keep("my keys/known_hosts", "") },
			want:    exit.TrustSourceUnreadable,
		},
	}
	for _, test := range refusals {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			_, addresses := w.relayed(t)
			s := w.operatorSite(t, addresses, test.section)
			if test.prepare != nil {
				test.prepare(s)
			}
			offer := s.offer(ctx)
			if !slices.Equal(offer.Keys, []HostKey{key}) {
				t.Fatalf("FetchHostKeys: got %+v, want the one key of the server", offer)
			}
			keys, err := s.dialer.RecordedKeys(ctx, offer)
			if e := structured(t, err); e.Code != test.want || e.Class != exit.Refused || e.Scope.Server != "web1" || len(keys) != 0 {
				t.Errorf("RecordedKeys: got the keys %+v and the error %+v, want no key and the code %s", keys, e, test.want)
			}
		})
	}

	// "none" in both lists, and no key in any file: the server is new.
	t.Run("no_file", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		_, addresses := w.relayed(t)
		s := w.operatorSite(t, addresses, func(*site) string {
			return "    UserKnownHostsFile none\n    GlobalKnownHostsFile none\n"
		})
		if keys, err := s.dialer.RecordedKeys(ctx, s.offer(ctx)); err != nil || len(keys) != 0 {
			t.Errorf("RecordedKeys: got %+v and the error %v, want no key and none", keys, err)
		}
		_, _ = s.refused(ctx, exit.SSHHostKeyUnknown)
	})
}
