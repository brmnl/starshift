package transport

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/exit"
)

const (
	// filesPlaceholder is written in the golden files in place of the
	// folder that holds the known hosts files of a test.
	filesPlaceholder = "<files>"
	// lookupWeb1 is the lookup name of the server of the tests.
	lookupWeb1 = "[203.0.113.10]:2222"
)

// sourcesFake is a dialer with the operator profile whose stand-in prints
// an effective configuration that names known hosts files of the test.
type sourcesFake struct {
	*fake
	// folder holds the known hosts files of the test.
	folder string
}

// knownHostsSettings returns the two settings of an effective
// configuration that list known hosts files, as the client prints them.
func knownHostsSettings(user, global string) string {
	return "globalknownhostsfile " + global + "\nuserknownhostsfile " + user + "\n"
}

// newSourcesFake creates a dialer with the given profile for the server
// web1, whose lookup name is lookupWeb1. The function returns what the
// stand-in adds to its effective configuration, given the folder for the
// known hosts files of the test. The system-wide files of the trust
// sources are two files of that folder, so that the test reads no file of
// the machine.
func newSourcesFake(t *testing.T, profile Profile, trusted sources, added func(folder string) string) *sourcesFake {
	t.Helper()
	folder := t.TempDir()
	servers := []Server{
		{Name: "web1", Host: "203.0.113.10", User: "deploy", Port: 2222},
		{Name: "web2", Host: "203.0.113.11", User: "deploy"},
	}
	f := newFake(t, behaviour{Effective: effectiveOutput{Added: added(folder)}}, Settings{Profile: profile}, servers, trusted)
	f.dialer.trust.system = []string{filepath.Join(folder, "system_known_hosts"), filepath.Join(folder, "system_known_hosts2")}
	return &sourcesFake{fake: f, folder: folder}
}

// write writes a known hosts file of the test and returns its path.
func (f *sourcesFake) write(name string, lines ...string) string {
	f.t.Helper()
	path := filepath.Join(f.folder, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		f.t.Fatalf("creating the folder of %s: %v", name, err)
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		f.t.Fatalf("writing %s: %v", name, err)
	}
	return path
}

// recorded returns what RecordedKeys returns for the server web1 when it
// offers the keys.
func (f *sourcesFake) recorded(keys ...HostKey) ([]RecordedKey, error) {
	f.t.Helper()
	return f.dialer.RecordedKeys(context.Background(), HostKeyOffer{Server: "web1", Name: lookupWeb1, Keys: keys})
}

// resolutions returns the starts of the stand-in that printed an
// effective configuration.
func (f *sourcesFake) resolutions() []record {
	f.t.Helper()
	var records []record
	for _, r := range starts(f.t, f.directory) {
		if slices.Contains(r.Args, "-G") {
			records = append(records, r)
		}
	}
	return records
}

// inFile returns the recorded key that a file of the operator holds in
// the given line.
func inFile(key HostKey, file string, line int) RecordedKey {
	return RecordedKey{Type: key.Type(), Fingerprint: key.Fingerprint(), Source: "the file " + strconv.Quote(file), Line: line}
}

// Spec: HST-010, HST-023
func TestRecordedKeys_FilesOfTheEffectiveConfiguration(t *testing.T) {
	first, second, third, fourth := exampleKey(t, 1), exampleRSAKey(t, 2), exampleKey(t, 3), exampleKey(t, 4)
	in := func(folder, name string) string { return filepath.Join(folder, name) }
	tests := []struct {
		name string
		// settings returns the two settings of the effective configuration.
		settings func(folder string) string
		// files holds the content of the known hosts files, by their names
		// in the folder of the test.
		files map[string][]string
		// want holds the keys with the name of their file and their line.
		want []struct {
			key  HostKey
			file string
			line int
		}
	}{
		{
			// The file that only the configuration of the operator names.
			name:     "file_of_the_user",
			settings: func(folder string) string { return knownHostsSettings(in(folder, "extra/known_hosts"), noKnownHosts) },
			files:    map[string][]string{"extra/known_hosts": {"# keys", recordLine(lookupWeb1, first, "")}},
			want: []struct {
				key  HostKey
				file string
				line int
			}{{first, "extra/known_hosts", 2}},
		},
		{
			// Every entry of both settings, in the order of the client:
			// the files of the user, then the global files.
			name: "several_files_of_both_settings",
			settings: func(folder string) string {
				return knownHostsSettings(in(folder, "one")+" "+in(folder, "two")+" "+in(folder, "one"), in(folder, "global")+" "+in(folder, "two"))
			},
			files: map[string][]string{
				"one":    {recordLine(lookupWeb1, first, "")},
				"two":    {recordLine("other.example.com", fourth, ""), recordLine("[203.0.113.*]:2222,!web9", second, "")},
				"global": {recordLine(hashed(lookupWeb1), third, "")},
			},
			want: []struct {
				key  HostKey
				file string
				line int
			}{{first, "one", 1}, {second, "two", 2}, {third, "global", 1}},
		},
		{
			// The client has replaced "~", its tokens and the variables of
			// its environment before it prints a file of the user. What
			// it prints is the path, and nothing in it is replaced again.
			name: "path_that_the_client_expanded",
			settings: func(folder string) string {
				return knownHostsSettings(in(folder, "100%d/~known_${HOME}_%h"), noKnownHosts)
			},
			files: map[string][]string{"100%d/~known_${HOME}_%h": {recordLine(lookupWeb1, first, "")}},
			want: []struct {
				key  HostKey
				file string
				line int
			}{{first, "100%d/~known_${HOME}_%h", 1}},
		},
		{
			// A file that does not exist holds no key, and a folder that
			// lies in the place of a file of its path does not either.
			name: "files_that_do_not_exist",
			settings: func(folder string) string {
				return knownHostsSettings(in(folder, "missing")+" "+in(folder, "one/below")+" "+in(folder, "one"), in(folder, "no/such/folder"))
			},
			files: map[string][]string{"one": {recordLine(lookupWeb1, first, "")}},
			want: []struct {
				key  HostKey
				file string
				line int
			}{{first, "one", 1}},
		},
		{
			// "none" names no file. The files that the account has by
			// default are then no trust source, and neither are the
			// system-wide files, which the setting of the operator
			// replaces for the client as well.
			name:     "none_in_both_settings",
			settings: func(string) string { return knownHostsSettings("NONE", noKnownHosts) },
			files:    map[string][]string{"system_known_hosts2": {recordLine(lookupWeb1, second, "")}},
		},
		{
			// Without a setting of the operator the client states its
			// default for the global files, and the system-wide files of
			// the trust sources stand for it.
			name: "default_of_the_global_files",
			settings: func(string) string {
				return knownHostsSettings(noKnownHosts, strings.Join(defaultGlobalKnownHosts(), " "))
			},
			files: map[string][]string{"system_known_hosts2": {recordLine(lookupWeb1, second, "")}},
			want: []struct {
				key  HostKey
				file string
				line int
			}{{second, "system_known_hosts2", 1}},
		},
		{
			// A key under another name, and a line under the address
			// without the port, are no keys of the server.
			name:     "lines_of_other_names",
			settings: func(folder string) string { return knownHostsSettings(in(folder, "one"), noKnownHosts) },
			files: map[string][]string{"one": {
				recordLine("203.0.113.10", first, ""),
				recordLine("[203.0.113.10]:22", second, ""),
				recordLine("[203.0.113.11]:2222", third, ""),
				"[203.0.113.10]:2222 ssh-ed25519 broken",
			}},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			f := newSourcesFake(t, ProfileOperator, sources{}, test.settings)
			for name, lines := range test.files {
				f.write(name, lines...)
			}
			var want []RecordedKey
			for _, w := range test.want {
				want = append(want, inFile(w.key, filepath.Join(f.folder, w.file), w.line))
			}
			// The server offers a key that no source holds: the keys of
			// the sources are returned, and nothing stands in the way of
			// the decision.
			got, err := f.recorded(exampleKey(t, 9))
			if err != nil || !slices.Equal(got, want) {
				t.Errorf("RecordedKeys: got\n%+v\nand the error %v, want\n%+v\nand none", got, err, want)
			}
			// The client printed its configuration and opened no
			// connection, and nothing was written.
			if got := f.resolutions(); len(got) != 1 || got[0].Args[len(got[0].Args)-1] != "203.0.113.10" || len(f.opening())+len(f.fetching()) != 0 {
				t.Errorf("starts of the client: got %d that print the effective configuration, want 1 for the server and no other start", len(got))
			}
			if names := entries(t, f.project); len(names) != 0 {
				t.Errorf("folder of the project: got %v, want nothing written", names)
			}
		})
	}
}

// Spec: HST-010, HST-023, HST-029
func TestRecordedKeys_SourcesThatCannotBeRead(t *testing.T) {
	offered, other := exampleKey(t, 1), exampleKey(t, 2)
	in := func(folder, name string) string { return filepath.Join(folder, name) }
	many := func(folder string) string {
		files := make([]string, 0, maxKnownHostsFiles+1)
		for i := range maxKnownHostsFiles + 1 {
			files = append(files, in(folder, "file"+strconv.Itoa(i)))
		}
		return strings.Join(files, " ")
	}
	tests := []struct {
		name     string
		settings func(folder string) string
		// prepare creates what the settings name.
		prepare func(t *testing.T, f *sourcesFake)
		// modes states that the case relies on the modes of a file, which
		// do not hold the superuser back.
		modes bool
		// want holds texts of the cause.
		want   []string
		golden bool
	}{
		{
			name:     "file_that_the_account_may_not_read",
			settings: func(folder string) string { return knownHostsSettings(in(folder, "locked"), noKnownHosts) },
			prepare: func(t *testing.T, f *sourcesFake) {
				t.Helper()
				if err := os.Chmod(f.write("locked", recordLine(lookupWeb1, other, "")), 0); err != nil {
					t.Fatalf("removing the modes of the file: %v", err)
				}
			},
			modes:  true,
			want:   []string{`the known hosts file "<files>/locked" cannot be read: "permission denied"`},
			golden: true,
		},
		{
			name:     "folder_that_the_account_may_not_search",
			settings: func(folder string) string { return knownHostsSettings(noKnownHosts, in(folder, "closed/known_hosts")) },
			prepare: func(t *testing.T, f *sourcesFake) {
				t.Helper()
				f.write("closed/known_hosts", recordLine(lookupWeb1, other, ""))
				closed := filepath.Join(f.folder, "closed")
				if err := os.Chmod(closed, 0); err != nil {
					t.Fatalf("removing the modes of the folder: %v", err)
				}
				t.Cleanup(func() {
					if err := os.Chmod(closed, 0o700); err != nil { //nolint:gosec // The folder lies in a temporary directory of the test.
						t.Errorf("restoring the modes of the folder: %v", err)
					}
				})
			},
			modes: true,
			want:  []string{`the known hosts file "<files>/closed/known_hosts" cannot be read: "permission denied"`},
		},
		{
			name:     "folder_in_the_place_of_a_file",
			settings: func(folder string) string { return knownHostsSettings(in(folder, "folder"), noKnownHosts) },
			prepare: func(_ *testing.T, f *sourcesFake) {
				f.write("folder/keep", "")
			},
			want:   []string{`the known hosts file "<files>/folder" exists and is no regular file`},
			golden: true,
		},
		{
			// The file is not opened: a reader of a named pipe would wait
			// for a writer without end.
			name:     "named_pipe",
			settings: func(folder string) string { return knownHostsSettings(in(folder, "pipe"), noKnownHosts) },
			prepare: func(t *testing.T, f *sourcesFake) {
				t.Helper()
				if err := syscall.Mkfifo(filepath.Join(f.folder, "pipe"), 0o600); err != nil {
					t.Fatalf("creating the named pipe: %v", err)
				}
			},
			want: []string{`the known hosts file "<files>/pipe" exists and is no regular file`},
		},
		{
			name:     "file_that_is_larger_than_the_limit",
			settings: func(folder string) string { return knownHostsSettings(in(folder, "large"), noKnownHosts) },
			prepare: func(t *testing.T, f *sourcesFake) {
				t.Helper()
				if err := os.Truncate(f.write("large", recordLine(lookupWeb1, other, "")), maxKnownHostsSize+1); err != nil {
					t.Fatalf("extending the file: %v", err)
				}
			},
			want: []string{`the known hosts file "<files>/large" is larger than the 8MiB that are read of a known hosts file`},
		},
		{
			name: "system_wide_file_that_is_a_folder",
			settings: func(string) string {
				return knownHostsSettings(noKnownHosts, strings.Join(defaultGlobalKnownHosts(), " "))
			},
			prepare: func(_ *testing.T, f *sourcesFake) {
				f.write("system_known_hosts/keep", "")
			},
			want: []string{`the known hosts file "<files>/system_known_hosts" exists and is no regular file`},
		},
		{
			// The client prints a path with a space without quotes.
			name: "path_with_a_space",
			settings: func(folder string) string {
				return knownHostsSettings(in(folder, "one")+" "+in(folder, "my keys/known_hosts"), noKnownHosts)
			},
			prepare: func(_ *testing.T, f *sourcesFake) {
				f.write("my keys/known_hosts", recordLine(lookupWeb1, other, ""))
			},
			want:   []string{`the setting UserKnownHostsFile of the effective configuration of the OpenSSH client holds the entry "keys/known_hosts", which is not read as a file`},
			golden: true,
		},
		{
			name:     "relative_path",
			settings: func(string) string { return knownHostsSettings("known_hosts", noKnownHosts) },
			want:     []string{`the setting UserKnownHostsFile of the effective configuration of the OpenSSH client holds the entry "known_hosts", which is not read as a file`},
		},
		{
			// The client takes a global file as the configuration writes
			// it, so "~" in it names no home directory.
			name:     "global_file_with_a_tilde",
			settings: func(string) string { return knownHostsSettings(noKnownHosts, "~/.ssh/shared_known_hosts") },
			want:     []string{`the setting GlobalKnownHostsFile of the effective configuration of the OpenSSH client holds the entry "~/.ssh/shared_known_hosts", which is not read as a file`},
		},
		{
			name:     "none_beside_a_file",
			settings: func(folder string) string { return knownHostsSettings(in(folder, "one")+" none", noKnownHosts) },
			want:     []string{`holds the entry "none", which is not read as a file`},
		},
		{
			name: "empty_entry",
			settings: func(folder string) string {
				return knownHostsSettings(in(folder, "one")+"  "+in(folder, "two"), noKnownHosts)
			},
			want: []string{`holds the entry "", which is not read as a file`},
		},
		{
			name: "path_with_a_control_character",
			settings: func(folder string) string {
				return knownHostsSettings(in(folder, "tab\tin")+" "+in(folder, "one"), noKnownHosts)
			},
			want: []string{`tab\tin", which is not read as a file`},
		},
		{
			name:     "more_files_than_the_client_accepts",
			settings: func(folder string) string { return knownHostsSettings(many(folder), noKnownHosts) },
			want:     []string{"the setting UserKnownHostsFile of the effective configuration of the OpenSSH client lists more than the 32 files that the client accepts"},
		},
		{
			// Two entries that are also one path with a space, which
			// exists: the list can be read in two ways.
			name: "entries_that_form_an_existing_path",
			settings: func(folder string) string {
				return knownHostsSettings(in(folder, "a")+" "+in(folder, "b"), noKnownHosts)
			},
			prepare: func(_ *testing.T, f *sourcesFake) {
				f.write("a "+filepath.Join(f.folder, "b"), recordLine(lookupWeb1, other, ""))
			},
			want:   []string{"the setting UserKnownHostsFile of the effective configuration of the OpenSSH client can be read in two ways", `/a <files>/b", which several entries form together, exists as well`},
			golden: true,
		},
		{
			name: "several_problems",
			settings: func(folder string) string {
				return knownHostsSettings(in(folder, "folder")+" "+in(folder, "missing"), "relative "+in(folder, "global"))
			},
			prepare: func(_ *testing.T, f *sourcesFake) {
				f.write("folder/keep", "")
			},
			want: []string{
				`the setting GlobalKnownHostsFile of the effective configuration of the OpenSSH client holds the entry "relative"`,
				`; the known hosts file "<files>/folder" exists and is no regular file`,
			},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if test.modes && os.Geteuid() == 0 {
				t.Skip("the superuser reads every file")
			}
			f := newSourcesFake(t, ProfileOperator, sources{}, test.settings)
			if test.prepare != nil {
				test.prepare(t, f)
			}
			started := time.Now()
			keys, err := f.recorded(offered)
			if waited := time.Since(started); waited > 5*time.Second {
				t.Errorf("RecordedKeys: returned after %s, want no wait for a file", waited)
			}
			e := structured(t, err)
			if e.Class != exit.Refused || e.Code != exit.TrustSourceUnreadable || e.Scope.Server != "web1" || e.Observed != observedNotRecorded || len(keys) != 0 {
				t.Fatalf("RecordedKeys: got the keys %+v, the class %d, the code %s, the server %q and the observed state %q, want no key, %d, %s, web1 and %q",
					keys, e.Class, e.Code, e.Scope.Server, e.Observed, exit.Refused, exit.TrustSourceUnreadable, observedNotRecorded)
			}
			cause := strings.ReplaceAll(e.Cause, f.folder, filesPlaceholder)
			for _, part := range append([]string{"with the operator profile", "the server web1, looked up under " + lookupWeb1}, test.want...) {
				if !strings.Contains(cause, part) {
					t.Errorf("cause: got %q, want %q in it", cause, part)
				}
			}
			if len(e.Next) != 2 || !strings.Contains(e.Next[1].Action, "--ssh-profile isolated") {
				t.Errorf("next actions: got %+v, want the correction and the isolated profile", e.Next)
			}
			if test.golden {
				golden(t, "sources/unreadable_"+test.name+".golden", errorText(e, f.folder, filesPlaceholder))
			}
		})
	}

	// A source that was read holds a key that the server offers: what
	// was read is enough to decide, whatever a source that cannot be read
	// holds.
	t.Run("offered_key_in_a_source_that_was_read", func(t *testing.T) {
		f := newSourcesFake(t, ProfileOperator, sources{}, func(folder string) string {
			return knownHostsSettings(in(folder, "folder")+" "+in(folder, "one"), "relative")
		})
		f.write("folder/keep", "")
		one := f.write("one", recordLine(lookupWeb1, other, ""), recordLine(lookupWeb1, offered, ""))
		keys, err := f.recorded(offered)
		if want := []RecordedKey{inFile(other, one, 1), inFile(offered, one, 2)}; err != nil || !slices.Equal(keys, want) {
			t.Errorf("RecordedKeys: got %+v and the error %v, want %+v and none", keys, err, want)
		}
	})

	// The keys that were read are returned with the error, for the
	// messages of the caller.
	t.Run("other_key_in_a_source_that_was_read", func(t *testing.T) {
		f := newSourcesFake(t, ProfileOperator, sources{}, func(folder string) string {
			return knownHostsSettings(in(folder, "folder")+" "+in(folder, "one"), noKnownHosts)
		})
		f.write("folder/keep", "")
		one := f.write("one", recordLine(lookupWeb1, other, ""))
		keys, err := f.recorded(offered)
		if e := structured(t, err); e.Code != exit.TrustSourceUnreadable || !slices.Equal(keys, []RecordedKey{inFile(other, one, 1)}) {
			t.Errorf("RecordedKeys: got %+v and the code %s, want the key of the file and %s", keys, e.Code, exit.TrustSourceUnreadable)
		}
	})
}

// Spec: HST-012, HST-029, HST-031
func TestRecordedKeys_KnownHostsCommand(t *testing.T) {
	offered, other := exampleKey(t, 1), exampleKey(t, 2)
	settings := func(command string) func(folder string) string {
		return func(folder string) string {
			return knownHostsSettings(filepath.Join(folder, "one"), noKnownHosts) + command
		}
	}
	t.Run("program_named", func(t *testing.T) {
		f := newSourcesFake(t, ProfileOperator, sources{}, settings("knownhostscommand /usr/local/bin/host-keys --token s3cret %H %t\n"))
		keys, err := f.recorded(offered)
		e := structured(t, err)
		if e.Class != exit.Refused || e.Code != exit.TrustKnownHostsCommand || e.Scope.Server != "web1" || e.Observed != observedNotRecorded || len(keys) != 0 {
			t.Fatalf("RecordedKeys: got the keys %+v and the error %+v, want no key and the code %s", keys, e, exit.TrustKnownHostsCommand)
		}
		// The arguments of the program are not repeated.
		for _, text := range append([]string{e.Message, e.Cause}, e.Next[0].Action, e.Next[1].Action) {
			if strings.Contains(text, "s3cret") || strings.Contains(text, "host-keys") {
				t.Errorf("error: got %q, want no part of the value of the setting", text)
			}
		}
		golden(t, "sources/known_hosts_command.golden", errorText(e))
		// The program is not started: the stand-in is the only program
		// that ran, and it printed the configuration.
		if got := starts(t, f.directory); len(got) != 2 || !slices.Contains(got[1].Args, "-G") {
			t.Errorf("starts of the client: got %d, want the version and the effective configuration", len(got))
		}
	})
	t.Run("program_named_and_another_key_in_a_file", func(t *testing.T) {
		f := newSourcesFake(t, ProfileOperator, sources{}, settings("knownhostscommand /usr/local/bin/host-keys %H\n"))
		one := f.write("one", recordLine(lookupWeb1, other, ""))
		keys, err := f.recorded(offered)
		if e := structured(t, err); e.Code != exit.TrustKnownHostsCommand || !slices.Equal(keys, []RecordedKey{inFile(other, one, 1)}) {
			t.Errorf("RecordedKeys: got %+v and the code %s, want the key of the file and %s", keys, e.Code, exit.TrustKnownHostsCommand)
		}
	})
	t.Run("program_named_and_the_offered_key_in_a_file", func(t *testing.T) {
		f := newSourcesFake(t, ProfileOperator, sources{}, settings("knownhostscommand /usr/local/bin/host-keys %H\n"))
		one := f.write("one", recordLine(lookupWeb1, offered, ""))
		keys, err := f.recorded(offered, other)
		if err != nil || !slices.Equal(keys, []RecordedKey{inFile(offered, one, 1)}) {
			t.Errorf("RecordedKeys: got %+v and the error %v, want the key of the file and none", keys, err)
		}
	})
	t.Run("no_program", func(t *testing.T) {
		for _, command := range []string{"", "knownhostscommand none\n", "knownhostscommand NONE\n"} {
			f := newSourcesFake(t, ProfileOperator, sources{}, settings(command))
			if keys, err := f.recorded(offered); err != nil || len(keys) != 0 {
				t.Errorf("RecordedKeys with %q: got %+v and the error %v, want no key and none", command, keys, err)
			}
		}
	})
	t.Run("isolated_profile", func(t *testing.T) {
		f := newSourcesFake(t, ProfileIsolated, sources{}, settings("knownhostscommand /usr/local/bin/host-keys %H\n"))
		if keys, err := f.recorded(offered); err != nil || len(keys) != 0 {
			t.Errorf("RecordedKeys: got %+v and the error %v, want no key and none", keys, err)
		}
	})
}

// Spec: HST-022, HST-027, HST-031
func TestRecordedKeys_Markers(t *testing.T) {
	offered, second, authority := exampleKey(t, 1), exampleRSAKey(t, 2), exampleKey(t, 7)
	settings := func(folder string) string {
		return knownHostsSettings(filepath.Join(folder, "one"), noKnownHosts)
	}
	marked := func(marker, names string, key HostKey) string {
		return marker + " " + recordLine(names, key, "")
	}

	authorities := []struct {
		name  string
		lines []string
		want  exit.Code
		// keys is the number of keys that are returned.
		keys int
	}{
		{name: "authority_for_the_lookup_name", lines: []string{marked(markerAuthority, lookupWeb1, authority)}, want: exit.TrustCertificateAuthority},
		{name: "authority_for_every_name", lines: []string{"# authority", marked(markerAuthority, "*", authority)}, want: exit.TrustCertificateAuthority},
		// The client looks a server with a port of its own up a second
		// time under its address alone.
		{name: "authority_for_the_address_without_the_port", lines: []string{marked(markerAuthority, "203.0.113.*", authority)}, want: exit.TrustCertificateAuthority},
		{name: "authority_for_a_hashed_name", lines: []string{marked(markerAuthority, hashed(lookupWeb1), authority)}, want: exit.TrustCertificateAuthority},
		{name: "authority_and_another_key", lines: []string{marked(markerAuthority, "*", authority), recordLine(lookupWeb1, second, "")}, want: exit.TrustCertificateAuthority, keys: 1},
		{name: "authority_for_other_names", lines: []string{marked(markerAuthority, "*.example.com,!203.0.113.10", authority), marked(markerAuthority, "[203.0.113.10]:2200", authority)}},
		// The exclusion holds for the lookup name, and the names of the
		// line still hold the address alone: the line can apply.
		{name: "authority_that_excludes_the_lookup_name", lines: []string{marked(markerAuthority, "*,![203.0.113.10]:2222", authority)}, want: exit.TrustCertificateAuthority},
		// A source holds an offered key: its keys decide.
		{name: "authority_and_the_offered_key", lines: []string{marked(markerAuthority, "*", authority), recordLine(lookupWeb1, offered, "")}, keys: 1},
		// The key of an authority is no key of the server.
		{name: "authority_with_the_offered_key", lines: []string{marked(markerAuthority, "*", offered)}, want: exit.TrustCertificateAuthority},
	}
	for _, test := range authorities {
		t.Run(test.name, func(t *testing.T) {
			f := newSourcesFake(t, ProfileOperator, sources{}, settings)
			one := f.write("one", test.lines...)
			keys, err := f.recorded(offered)
			if len(keys) != test.keys {
				t.Errorf("RecordedKeys: got the keys %+v, want %d", keys, test.keys)
			}
			if test.want == "" {
				if err != nil {
					t.Errorf("RecordedKeys: got the error %v, want none", err)
				}
				return
			}
			e := structured(t, err)
			if e.Class != exit.Refused || e.Code != test.want || e.Scope.Server != "web1" || e.Observed != observedNotRecorded {
				t.Fatalf("RecordedKeys: got the error %+v, want the code %s", e, test.want)
			}
			if !strings.Contains(e.Cause, "the file "+strconv.Quote(one)+", line ") || !strings.Contains(e.Cause, "SHA256:") {
				t.Errorf("cause: got %q, want the file, the line and the fingerprint of the key of the authority", e.Cause)
			}
			if test.name == "authority_for_every_name" {
				golden(t, "sources/certificate_authority.golden", errorText(e, f.folder, filesPlaceholder))
			}
		})
	}

	// The project file is a trust source of both profiles.
	t.Run("authority_in_the_project_file_with_the_isolated_profile", func(t *testing.T) {
		f := newSourcesFake(t, ProfileIsolated, sources{}, settings)
		writeProjectFile(t, f.project, marked(markerAuthority, "[203.0.113.10]:*", authority)+"\n")
		_, err := f.recorded(offered)
		if e := structured(t, err); e.Code != exit.TrustCertificateAuthority || !strings.Contains(e.Cause, "the project file .starshift/known_hosts, line 1") {
			t.Errorf("RecordedKeys: got the error %+v, want the code %s and the line of the project file", e, exit.TrustCertificateAuthority)
		}
		if got := f.resolutions(); len(got) != 0 {
			t.Errorf("starts of the client that print the effective configuration: got %d, want none with the isolated profile", len(got))
		}
	})

	revocations := []struct {
		name string
		// project and operator hold the lines of the project file and of
		// the file of the operator.
		project  []string
		operator []string
		offers   []HostKey
		revoked  bool
	}{
		{name: "revoked_for_every_name", operator: []string{marked(markerRevoked, "*", offered)}, offers: []HostKey{offered}, revoked: true},
		{name: "revoked_for_the_lookup_name", operator: []string{marked(markerRevoked, lookupWeb1, second)}, offers: []HostKey{offered, second}, revoked: true},
		{name: "revoked_for_the_address_without_the_port", operator: []string{marked(markerRevoked, "203.0.113.10", offered)}, offers: []HostKey{offered}, revoked: true},
		// The revocation counts also where the project file holds the key.
		{
			name:    "revoked_key_that_the_project_file_holds",
			project: []string{recordLine(lookupWeb1, offered, "web1")}, operator: []string{marked(markerRevoked, "*", offered)},
			offers: []HostKey{offered}, revoked: true,
		},
		{
			name:    "revoked_in_the_project_file",
			project: []string{recordLine(lookupWeb1, offered, "web1"), marked(markerRevoked, "*", offered)},
			offers:  []HostKey{offered}, revoked: true,
		},
		{name: "another_key_revoked", operator: []string{marked(markerRevoked, "*", second)}, offers: []HostKey{offered}},
		{name: "offered_key_revoked_for_another_name", operator: []string{marked(markerRevoked, "*.example.com", offered)}, offers: []HostKey{offered}},
	}
	for _, test := range revocations {
		t.Run(test.name, func(t *testing.T) {
			f := newSourcesFake(t, ProfileOperator, sources{}, settings)
			if len(test.project) > 0 {
				writeProjectFile(t, f.project, strings.Join(test.project, "\n")+"\n")
			}
			f.write("one", test.operator...)
			_, err := f.recorded(test.offers...)
			if !test.revoked {
				if err != nil {
					t.Errorf("RecordedKeys: got the error %v, want none", err)
				}
				return
			}
			e := structured(t, err)
			if e.Class != exit.Refused || e.Code != exit.SSHHostKeyRevoked || e.Scope.Server != "web1" || e.Observed != observedNotRecorded {
				t.Fatalf("RecordedKeys: got the error %+v, want the code %s", e, exit.SSHHostKeyRevoked)
			}
			if !strings.Contains(e.Cause, "the fingerprint ") || !strings.Contains(e.Cause, ", line ") {
				t.Errorf("cause: got %q, want the fingerprint of the revoked key and the place of its line", e.Cause)
			}
			if test.name == "revoked_for_every_name" {
				golden(t, "sources/revoked.golden", errorText(e, f.folder, filesPlaceholder))
			}
		})
	}
}

// Spec: HST-010, HST-023, HST-031
func TestRecordedKeys_IsolatedProfile(t *testing.T) {
	offered, other := exampleKey(t, 1), exampleKey(t, 2)
	// Everything that the operator profile reads names a key or stands in
	// the way. The isolated profile reads none of it and does not start
	// the client for it.
	f := newSourcesFake(t, ProfileIsolated, sources{knownHosts: recordLine(lookupWeb1, other, "") + "\n"}, func(folder string) string {
		return knownHostsSettings(filepath.Join(folder, "one")+" relative", filepath.Join(folder, "folder")) + "knownhostscommand /usr/local/bin/host-keys %H\n"
	})
	f.write("one", markerAuthority+" "+recordLine("*", exampleKey(t, 7), ""), recordLine(lookupWeb1, exampleKey(t, 3), ""))
	f.write("folder/keep", "")
	f.write("system_known_hosts", recordLine(lookupWeb1, exampleKey(t, 4), ""))
	writeProjectFile(t, f.project, recordLine(lookupWeb1, exampleRSAKey(t, 5), "web1")+"\n")

	keys, err := f.recorded(offered)
	want := []RecordedKey{
		{Type: "ssh-rsa", Fingerprint: exampleRSAKey(t, 5).Fingerprint(), Source: sourceProject, Line: 1},
		{Type: "ssh-ed25519", Fingerprint: other.Fingerprint(), Source: sourceVariable, Line: 1},
	}
	if err != nil || !slices.Equal(keys, want) {
		t.Errorf("RecordedKeys: got %+v and the error %v, want the keys of the project file and of the variable, %+v, and none", keys, err, want)
	}
	if got := starts(t, f.directory); len(got) != 1 {
		t.Errorf("starts of the client: got %d, want the one that read the version", len(got))
	}
}

// Spec: HST-010, HST-020
func TestRecordedKeys_EffectiveConfiguration(t *testing.T) {
	offered := exampleKey(t, 1)
	key := keyFile(t)
	servers := []Server{
		{Name: "web1", Host: "203.0.113.10", User: "deploy", Port: 2222, IdentityFile: key},
		{Name: "web2", Host: "203.0.113.11", User: "deploy"},
	}
	settings := knownHostsSettings(noKnownHosts, noKnownHosts)

	// The check of the identity and the trust sources of a server read
	// one output of the client.
	t.Run("one_start_for_a_server", func(t *testing.T) {
		f := newFake(t, behaviour{Effective: effectiveOutput{Added: settings}}, Settings{Profile: ProfileOperator}, servers)
		f.dialer.trust.system = nil
		ctx := context.Background()
		for range 2 {
			if _, err := f.dialer.RecordedKeys(ctx, HostKeyOffer{Server: "web1", Name: lookupWeb1, Keys: []HostKey{offered}}); err != nil {
				t.Fatalf("RecordedKeys: got the error %v, want none", err)
			}
			if err := f.dialer.CheckIdentity(ctx, "web1"); err != nil {
				t.Fatalf("CheckIdentity: got the error %v, want none", err)
			}
		}
		f.connect("web1")
		if _, err := f.dialer.RecordedKeys(ctx, HostKeyOffer{Server: "web2", Name: "203.0.113.11", Keys: []HostKey{offered}}); err != nil {
			t.Fatalf("RecordedKeys for web2: got the error %v, want none", err)
		}
		var resolved []string
		for _, start := range starts(t, f.directory) {
			if slices.Contains(start.Args, "-G") {
				resolved = append(resolved, start.Args[len(start.Args)-1])
				// The client is given the generated file and no trust
				// source: it prints what the configuration states.
				if slices.ContainsFunc(start.Args, func(argument string) bool { return strings.Contains(argument, "KnownHostsFile") }) {
					t.Errorf("start %q: got an option for known hosts files, want none", start.Args)
				}
			}
		}
		if want := []string{"203.0.113.10", "203.0.113.11"}; !slices.Equal(resolved, want) {
			t.Errorf("starts that print the effective configuration: got %q, want one for each server, %q", resolved, want)
		}
	})

	failures := []struct {
		name      string
		effective effectiveOutput
		want      string
	}{
		{name: "configuration_not_accepted", effective: effectiveOutput{Log: effectiveLog, Status: 255}, want: "Bad configuration option"},
		{name: "output_without_the_known_hosts_files", effective: effectiveOutput{Added: "hashknownhosts no\n"}, want: "does not name its known hosts files"},
		{name: "output_without_the_files_of_the_user", effective: effectiveOutput{Added: "globalknownhostsfile none\n"}, want: "does not name its known hosts files"},
		{name: "output_without_the_global_files", effective: effectiveOutput{Added: "userknownhostsfile none\nglobalknownhostsfile\n"}, want: "does not name its known hosts files"},
		{name: "output_that_is_too_long", effective: effectiveOutput{Added: settings + strings.Repeat("sendenv LC_"+strings.Repeat("X", 89)+"\n", clientTextLimit/100)}, want: "too long to be read to its end"},
		{name: "no_answer", effective: effectiveOutput{Hang: true}, want: "within 200ms"},
	}
	for _, test := range failures {
		t.Run(test.name, func(t *testing.T) {
			f := newFake(t, behaviour{Effective: test.effective}, Settings{Profile: ProfileOperator}, servers)
			f.dialer.trust.system = nil
			// Only the case without an answer waits for the limit; the others
			// get a limit that a loaded machine never reaches.
			f.dialer.resolveLimit = 30 * time.Second
			if test.effective.Hang {
				f.dialer.resolveLimit = 200 * time.Millisecond
			}
			keys, err := f.dialer.RecordedKeys(context.Background(), HostKeyOffer{Server: "web1", Name: lookupWeb1, Keys: []HostKey{offered}})
			e := structured(t, err)
			if e.Class != exit.Refused || e.Code != exit.SSHUnclassified || e.Scope.Server != "web1" || len(keys) != 0 {
				t.Errorf("RecordedKeys: got the keys %+v and the error %+v, want no key and the code %s", keys, e, exit.SSHUnclassified)
			}
			// An output that was read and does not name the files is found
			// after the keys of the server were read.
			if notNamed := strings.Contains(test.want, "does not name"); (e.Observed == observedNotRecorded) != notNamed || (e.Observed == notStarted) == notNamed {
				t.Errorf("observed state: got %q, want %q exactly for an output without the known hosts files, and %q otherwise", e.Observed, observedNotRecorded, notStarted)
			}
			if !strings.Contains(e.Cause, test.want) {
				t.Errorf("cause: got %q, want %q in it", e.Cause, test.want)
			}
		})
	}

	// A start that failed is made again, and its failure is not kept.
	t.Run("start_that_failed_is_made_again", func(t *testing.T) {
		f := newFake(t, behaviour{Effective: effectiveOutput{Log: effectiveLog, Status: 255}}, Settings{Profile: ProfileOperator}, servers)
		f.dialer.trust.system = nil
		offer := HostKeyOffer{Server: "web1", Name: lookupWeb1, Keys: []HostKey{offered}}
		if _, err := f.dialer.RecordedKeys(context.Background(), offer); err == nil {
			t.Fatalf("RecordedKeys: got no error, want one from a configuration that the client does not accept")
		}
		f.behave(behaviour{Output: "OpenSSH_9.9p1\n", Effective: effectiveOutput{Added: settings}})
		if _, err := f.dialer.RecordedKeys(context.Background(), offer); err != nil {
			t.Errorf("RecordedKeys after the configuration was corrected: got the error %v, want none", err)
		}
	})

	t.Run("calls_that_are_refused", func(t *testing.T) {
		f := newFake(t, behaviour{Effective: effectiveOutput{Added: settings}}, Settings{Profile: ProfileOperator}, servers)
		f.dialer.trust.system = nil
		ctx := context.Background()
		for _, name := range []string{"", "*", "web1.example.com,203.0.113.10", "[web1.example.com]", "web 1"} {
			if keys, err := f.dialer.RecordedKeys(ctx, HostKeyOffer{Server: "web1", Name: name, Keys: []HostKey{offered}}); err == nil || keys != nil {
				t.Errorf("RecordedKeys for the name %q: got %+v and no error, want an error for a text that is no lookup name", name, keys)
			}
		}
		if _, err := f.dialer.RecordedKeys(ctx, HostKeyOffer{Server: "web9", Name: lookupWeb1}); err == nil {
			t.Errorf("RecordedKeys for a server without a section: got no error, want one")
		}
		if got := starts(t, f.directory); len(got) != 1 {
			t.Errorf("starts of the client: got %d, want the one that read the version", len(got))
		}
		ended, cancel := context.WithCancel(ctx)
		cancel()
		f.behave(behaviour{Output: "OpenSSH_9.9p1\n", Effective: effectiveOutput{Hang: true}})
		if _, err := f.dialer.RecordedKeys(ended, HostKeyOffer{Server: "web1", Name: lookupWeb1}); !errors.Is(err, context.Canceled) {
			t.Errorf("RecordedKeys with a context that has ended: got the error %v, want one that wraps %v", err, context.Canceled)
		}
		if err := f.dialer.Close(ctx); err != nil {
			t.Fatalf("Close: got the error %v, want none", err)
		}
		if _, err := f.dialer.RecordedKeys(ctx, HostKeyOffer{Server: "web1", Name: lookupWeb1}); !errors.Is(err, ErrDialerClosed) {
			t.Errorf("RecordedKeys after Close: got the error %v, want %v", err, ErrDialerClosed)
		}
	})

	// A file of starshift that cannot be read is an error of its own.
	t.Run("project_file_that_cannot_be_read", func(t *testing.T) {
		f := newFake(t, behaviour{Effective: effectiveOutput{Added: settings}}, Settings{Profile: ProfileOperator}, servers)
		f.dialer.trust.system = nil
		if err := os.MkdirAll(filepath.Join(f.project, ".starshift", "known_hosts"), 0o750); err != nil {
			t.Fatalf("creating a folder in the place of the project file: %v", err)
		}
		_, err := f.dialer.RecordedKeys(context.Background(), HostKeyOffer{Server: "web1", Name: lookupWeb1, Keys: []HostKey{offered}})
		if e := structured(t, err); e.Code != exit.TrustFile || e.Class != exit.Refused {
			t.Errorf("RecordedKeys: got the error %+v, want the code %s", e, exit.TrustFile)
		}
	})
}

// Spec: HST-010, HST-029
func TestFetchHostKeys_EffectiveConfiguration(t *testing.T) {
	offered := exampleKey(t, 1)
	settings := func(folder string) string {
		return knownHostsSettings(filepath.Join(folder, "one"), noKnownHosts)
	}
	fetched := func(f *sourcesFake) []attempt {
		return []attempt{{Log: fetchLog(filepath.Join(f.runtime.Path(), "no-program"), lookupWeb1, offered), Status: 255}, {Log: noKeyTypeLog, Status: 255}}
	}

	// The client prints its effective configuration before it connects,
	// and the trust sources are read from that output afterwards: also
	// when the context of the work has ended meanwhile.
	t.Run("operator_profile", func(t *testing.T) {
		f := newSourcesFake(t, ProfileOperator, sources{}, settings)
		one := f.write("one", recordLine(lookupWeb1, offered, ""))
		f.behave(behaviour{Attempts: fetched(f), Effective: effectiveOutput{Added: settings(f.folder)}})
		ctx, cancel := context.WithCancel(context.Background())
		offer, err := f.dialer.FetchHostKeys(ctx, "web1")
		if err != nil || !slices.Equal(offer.Keys, []HostKey{offered}) {
			t.Fatalf("FetchHostKeys: got %+v and the error %v, want the key of the server and none", offer, err)
		}
		var order []string
		for _, start := range f.withGenerated() {
			switch {
			case slices.Contains(start.Args, "-G"):
				order = append(order, "configuration")
			default:
				order = append(order, "fetch")
			}
		}
		if want := []string{"configuration", "fetch", "fetch", "fetch"}; !slices.Equal(order, want) {
			t.Errorf("starts of the client: got %q, want %q", order, want)
		}
		cancel()
		// The stand-in would not answer another start.
		f.behave(behaviour{Effective: effectiveOutput{Hang: true}})
		keys, err := f.dialer.RecordedKeys(ctx, offer)
		if want := []RecordedKey{inFile(offered, one, 1)}; err != nil || !slices.Equal(keys, want) {
			t.Errorf("RecordedKeys after the context has ended: got %+v and the error %v, want %+v and none", keys, err, want)
		}
		if got := f.resolutions(); len(got) != 1 {
			t.Errorf("starts that print the effective configuration: got %d, want 1", len(got))
		}
	})

	// A configuration that cannot be read is reported before a connection
	// to the server is opened.
	t.Run("configuration_that_cannot_be_read", func(t *testing.T) {
		f := newSourcesFake(t, ProfileOperator, sources{}, settings)
		f.behave(behaviour{Attempts: fetched(f), Effective: effectiveOutput{Log: effectiveLog, Status: 255}})
		_, err := f.dialer.FetchHostKeys(context.Background(), "web1")
		if e := structured(t, err); e.Code != exit.SSHUnclassified || e.Scope.Server != "web1" || !strings.Contains(e.Cause, "Bad configuration option") {
			t.Errorf("FetchHostKeys: got the error %+v, want the code %s and the text of the client", e, exit.SSHUnclassified)
		}
		if got := len(f.fetching()); got != 0 {
			t.Errorf("starts of the client that fetch a key: got %d, want none", got)
		}
	})

	t.Run("isolated_profile", func(t *testing.T) {
		f := newSourcesFake(t, ProfileIsolated, sources{}, settings)
		f.behave(behaviour{Attempts: fetched(f), Effective: effectiveOutput{Log: effectiveLog, Status: 255}})
		if _, err := f.dialer.FetchHostKeys(context.Background(), "web1"); err != nil {
			t.Fatalf("FetchHostKeys: got the error %v, want none", err)
		}
		if got := f.resolutions(); len(got) != 0 {
			t.Errorf("starts that print the effective configuration: got %d, want none with the isolated profile", len(got))
		}
	})
}

// Spec: HST-023
func TestKnownHostsEntries(t *testing.T) {
	tests := []struct {
		value string
		want  []string
		ok    bool
	}{
		{value: "none", ok: true},
		{value: "None", ok: true},
		{value: "/system/ssh_known_hosts /system/ssh_known_hosts2", want: []string{"/system/ssh_known_hosts", "/system/ssh_known_hosts2"}, ok: true},
		{value: "/home/operator/.ssh/known_hosts", want: []string{"/home/operator/.ssh/known_hosts"}, ok: true},
		// The path is taken as it is printed.
		{value: "/keys/../keys/100%d/~x/${HOME}", want: []string{"/keys/../keys/100%d/~x/${HOME}"}, ok: true},
		{value: "/x/", want: []string{"/x/"}, ok: true},
		{value: "/a /a", want: []string{"/a", "/a"}, ok: true},
		{value: ""},
		{value: " "},
		{value: "/a  /b"},
		{value: "/a "},
		{value: " /a"},
		{value: "none /a"},
		{value: "/a none"},
		{value: "none none"},
		{value: "~/.ssh/known_hosts"},
		{value: "%d/.ssh/known_hosts"},
		{value: "${HOME}/.ssh/known_hosts"},
		{value: "known_hosts"},
		{value: "/with space/known_hosts"},
		{value: "/a\t/b"},
		{value: "/a\r"},
		{value: "/a\x00b"},
		{value: "/a\xffb"},
		{value: strings.TrimSuffix(strings.Repeat("/a ", maxKnownHostsFiles), " "), want: slices.Repeat([]string{"/a"}, maxKnownHostsFiles), ok: true},
		{value: strings.TrimSuffix(strings.Repeat("/a ", maxKnownHostsFiles+1), " ")},
	}
	for _, test := range tests {
		got, reason, ok := knownHostsEntries(test.value)
		if ok != test.ok || !slices.Equal(got, test.want) || (reason == "") != ok {
			t.Errorf("knownHostsEntries(%q): got %q, the reason %q and %t, want %q and %t, with a reason exactly for a list that cannot be told", test.value, got, reason, ok, test.want, test.ok)
		}
	}
}

// Case HST-023-8: a connection with the operator profile is given the
// global known hosts files that the configuration of the operator names
// for the server, after the files of starshift, so that it accepts the
// servers that the client of the operator accepts. Without such a
// setting they are the system-wide files. A list that cannot be told
// gives no file, and the isolated profile reads no configuration at all.
//
// Spec: HST-023, HST-010
func TestConnect_GlobalKnownHostsOfTheOperator(t *testing.T) {
	const company = "/etc/company/known_hosts"
	tests := []struct {
		name    string
		profile Profile
		global  func(folder string) string
		// want holds the files after those of starshift; "<system>"
		// stands for the two system-wide files of the test.
		want     []string
		resolved bool
	}{
		{name: "default_of_the_client", profile: ProfileOperator, global: func(string) string { return strings.Join(defaultGlobalKnownHosts(), " ") }, want: []string{"<system>"}, resolved: true},
		{name: "files_of_the_operator", profile: ProfileOperator, global: func(string) string { return company + " /etc/company/known_hosts2" }, want: []string{company, "/etc/company/known_hosts2"}, resolved: true},
		{name: "one_file_and_a_system_wide_file", profile: ProfileOperator, global: func(string) string { return company + " /etc/ssh/ssh_known_hosts" }, want: []string{company, "/etc/ssh/ssh_known_hosts"}, resolved: true},
		{name: "no_file", profile: ProfileOperator, global: func(string) string { return noKnownHosts }, resolved: true},
		{name: "relative_entry_that_cannot_be_told", profile: ProfileOperator, global: func(string) string { return "known_hosts " + company }, resolved: true},
		{
			name: "path_with_a_space_that_cannot_be_told", profile: ProfileOperator, resolved: true,
			global: func(folder string) string { return filepath.Join(folder, "my keys", "known_hosts") },
		},
		{name: "isolated", profile: ProfileIsolated, global: func(string) string { return company }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newSourcesFake(t, tt.profile, sources{}, func(folder string) string {
				return knownHostsSettings(noKnownHosts, tt.global(folder))
			})
			f.write("my keys/known_hosts")
			connection, err := f.dialer.Connect(context.Background(), Target{Server: "web1"})
			if err != nil {
				t.Fatalf("Connect: got the error %v, want none", err)
			}
			f.note(connection)

			var master []string
			resolved := false
			for _, start := range f.withGenerated() {
				switch {
				case slices.Contains(start.Args, "-G"):
					resolved = true
				case slices.Contains(start.Args, "ControlMaster=yes"):
					master = start.Args
				}
			}
			if resolved != tt.resolved {
				t.Errorf("effective configuration read: got %t, want %t", resolved, tt.resolved)
			}
			var value string
			for _, argument := range master {
				if rest, found := strings.CutPrefix(argument, "GlobalKnownHostsFile="); found {
					value = rest
				}
			}
			files, err := splitArguments(value)
			if err != nil {
				t.Fatalf("value of GlobalKnownHostsFile %q: %v", value, err)
			}
			want := f.dialer.trust.files()
			for _, file := range tt.want {
				if file == "<system>" {
					want = append(want, f.dialer.trust.system...)
					continue
				}
				want = append(want, file)
			}
			if !slices.Equal(files, want) {
				t.Errorf("global known hosts files of the connection: got %q, want %q", files, want)
			}
			if user := slices.Contains(master, "UserKnownHostsFile=none"); user != (tt.profile == ProfileIsolated) {
				t.Errorf("UserKnownHostsFile=none on the command line: got %t, want it with the isolated profile only", user)
			}
		})
	}
}
