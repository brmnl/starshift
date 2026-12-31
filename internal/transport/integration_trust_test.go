//go:build integration

package transport

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/exit"
)

// hostKey returns the host key of the test server, which the test server
// read from its own files and not from a connection.
func (w *world) hostKey(t *testing.T) HostKey {
	t.Helper()
	return parseKey(t, w.server.HostKey)
}

// parseKey reads a key from its type and its text, separated by a space.
func parseKey(t *testing.T, text string) HostKey {
	t.Helper()
	keyType, encoded, _ := strings.Cut(text, " ")
	key, err := ParseHostKey(keyType, encoded)
	if err != nil {
		t.Fatalf("ParseHostKey: got the error %v, want none", err)
	}
	return key
}

// newHostKey generates a key of the type of the host key of the test
// server in a folder of the test. It is the host key of no server.
func newHostKey(t *testing.T) HostKey {
	t.Helper()
	file := filepath.Join(t.TempDir(), "other")
	generate := exec.CommandContext(context.Background(), "ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-C", "", "-f", file) //nolint:gosec // The program is a fixed name, and the path lies in a temporary directory of the test.
	if out, err := generate.CombinedOutput(); err != nil {
		t.Fatalf("generating a key: %v\n%s", err, out)
	}
	publicKey, err := os.ReadFile(file + ".pub") //nolint:gosec // The file lies in a temporary directory of the test.
	if err != nil {
		t.Fatalf("reading the public key: %v", err)
	}
	fields := strings.Fields(string(publicKey))
	if len(fields) < 2 {
		t.Fatalf("public key: got %q, want a key type and a key", publicKey)
	}
	return parseKey(t, fields[0]+" "+fields[1])
}

// relayed returns a relay to the test server and the one server entry
// that reaches the test server through it. The relay counts the
// connections that reach the server.
func (w *world) relayed(t *testing.T) (*relay, []address) {
	t.Helper()
	r := startRelay(t, "tcp", "127.0.0.1:0", w.target())
	return r, []address{{name: "web1", host: "127.0.0.1", port: r.port()}}
}

// lookupName returns the name under which the client looks the host key
// of a server entry up.
func lookupName(a address) string {
	return "[" + a.host + "]:" + strconv.Itoa(a.port)
}

// names returns the names in a folder, and none for a folder that does
// not exist.
func names(t *testing.T, folder string) []string {
	t.Helper()
	found, err := os.ReadDir(folder)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatalf("reading %s: %v", folder, err)
	}
	list := make([]string, 0, len(found))
	for _, entry := range found {
		list = append(list, entry.Name())
	}
	return list
}

// refused connects to the server web1 of the site and returns the error
// of a host key that was not accepted.
func (s *site) refused(ctx context.Context, want exit.Code) (*HostKeyError, *exit.StructuredError) {
	s.t.Helper()
	connection, err := s.dialer.Connect(ctx, Target{Server: "web1"})
	if err == nil {
		s.note(connection)
		s.t.Fatalf("Connect: got a connection, want the error %s", want)
	}
	e := structured(s.t, err)
	var failed *HostKeyError
	if !errors.As(err, &failed) {
		s.t.Fatalf("Connect: got the error %v, want a HostKeyError with the code %s", err, want)
	}
	if e.Code != want || failed.Code != want || e.Class != exit.Refused || e.Scope.Server != "web1" || failed.Server != "web1" {
		s.t.Errorf("error: got the code %s, the class %d and the server %q, want %s, %d and web1", e.Code, e.Class, e.Scope.Server, want, exit.Refused)
	}
	if e.Observed != "the connection was ended before authentication and was not tried again; no server was changed" {
		s.t.Errorf("observed state: got %q, want that the connection ended before authentication and was not tried again", e.Observed)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.retries) != 0 {
		s.t.Errorf("retries: got %d, want none", len(s.retries))
	}
	return failed, e
}

// Spec: HST-022, HST-023
func (w *world) testRecordedHostKey(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	// The project file holds further lines around the record.
	key := w.hostKey(t)
	direct := w.direct()
	content := "# Host keys of the project.\n\n" + recordLine(lookupName(direct[0]), key, "web1") + "\n" + recordLine("other.example.com", newHostKey(t), "other") + "\n"
	s := w.build(t, surroundings{addresses: direct, knownHosts: &content})
	connection := s.connect(ctx)

	want := VerifiedKey{PresentedKey: PresentedKey{Type: key.Type(), Fingerprint: key.Fingerprint()}, Source: "the project file .starshift/known_hosts", Line: 3}
	if got, ok := connection.HostKey(); !ok || got != want {
		t.Errorf("HostKey: got %+v and %t, want %+v", got, ok, want)
	}
	if stdout, _, outcome := output(ctx, t, connection, remoteEcho, nil); stdout != "out\n" || outcome != nil {
		t.Errorf("session: got %q and %v, want \"out\\n\" and none", stdout, outcome)
	}
	if err := connection.Close(ctx); err != nil {
		t.Errorf("Close: got the error %v, want none", err)
	}

	// A connection changes no file of the project and none of the home
	// directory.
	if got, err := os.ReadFile(s.project.File()); err != nil || string(got) != content {
		t.Errorf("project file: got %q and the error %v, want it byte for byte unchanged", got, err)
	}
	if got := names(t, filepath.Join(s.root, ".starshift")); !slices.Equal(got, []string{"known_hosts"}) {
		t.Errorf("folder of the project: got %v, want the project file only", got)
	}
	if got := names(t, s.home); len(got) != 0 {
		t.Errorf("home directory of the test: got %v, want nothing written", got)
	}
}

// Spec: HST-022, HST-025
func (w *world) testUnknownHostKey(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	link, addresses := w.relayed(t)
	s := w.build(t, surroundings{addresses: addresses, noProjectFile: true})
	failed, e := s.refused(ctx, exit.SSHHostKeyUnknown)

	// The error states the key that the server offered.
	key := w.hostKey(t)
	if failed.Presented != (PresentedKey{Type: key.Type(), Fingerprint: key.Fingerprint()}) || len(failed.Recorded) != 0 {
		t.Errorf("HostKeyError: got the presented key %+v and the recorded keys %+v, want the key of the server and none", failed.Presented, failed.Recorded)
	}
	for _, part := range []string{
		"the server web1, reached directly at 127.0.0.1 port " + strconv.Itoa(addresses[0].port) + ",",
		"the " + key.Type() + " host key with the SHA-256 fingerprint " + key.Fingerprint(),
		"none of the trust sources of the isolated profile holds it: the project file .starshift/known_hosts",
	} {
		if !strings.Contains(e.Cause, part) {
			t.Errorf("cause: got %q, want %q in it", e.Cause, part)
		}
	}
	if len(e.Next) != 1 || e.Next[0].Command != "starshift server trust --servers web1" || !strings.Contains(e.Next[0].Action, "through a trusted channel") {
		t.Errorf("next action: got %+v, want the command that records trust and the comparison through a trusted channel", e.Next)
	}

	// The connection was attempted once, and nothing was written: the key
	// is not recorded anywhere, and a second attempt is refused again.
	if got := link.accepted.Load(); got != 1 {
		t.Errorf("connection attempts that reached the server: got %d, want exactly 1", got)
	}
	if got := names(t, s.root); len(got) != 0 {
		t.Errorf("project root: got %v, want nothing written", got)
	}
	if got := names(t, s.home); len(got) != 0 {
		t.Errorf("home directory of the test: got %v, want nothing written", got)
	}
	_, _ = s.refused(ctx, exit.SSHHostKeyUnknown)
}

// Spec: HST-022
func (w *world) testUnknownHostKeyAtATerminal(t *testing.T) {
	t.Parallel()
	link, addresses := w.relayed(t)
	// The settings of an invocation at a terminal: the client is not in
	// batch mode and may ask questions. It asks none about a host key.
	s := w.build(t, surroundings{settings: Settings{Interactive: true}, addresses: addresses, noProjectFile: true})
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	started := time.Now()
	failed, _ := s.refused(ctx, exit.SSHHostKeyUnknown)
	if waited := time.Since(started); waited > 10*time.Second {
		t.Errorf("Connect: got the refusal after %s, want it at once, without a wait for an answer", waited.Round(time.Second))
	}
	if key := w.hostKey(t); failed.Presented.Fingerprint != key.Fingerprint() {
		t.Errorf("presented key: got %+v, want the key of the server, %s", failed.Presented, key.Fingerprint())
	}
	if got := link.accepted.Load(); got != 1 {
		t.Errorf("connection attempts that reached the server: got %d, want exactly 1", got)
	}
	if got := names(t, s.root); len(got) != 0 {
		t.Errorf("project root: got %v, want nothing written", got)
	}
}

// Spec: HST-026
func (w *world) testChangedHostKey(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	link, addresses := w.relayed(t)
	// The project recorded another key for the address, as for a server
	// that was reinstalled since.
	recorded := newHostKey(t)
	content := "# Host keys of the project.\n" + recordLine(lookupName(addresses[0]), recorded, "web1") + "\n"
	s := w.build(t, surroundings{addresses: addresses, knownHosts: &content})
	failed, e := s.refused(ctx, exit.SSHHostKeyChanged)

	presented := w.hostKey(t)
	if failed.Presented != (PresentedKey{Type: presented.Type(), Fingerprint: presented.Fingerprint()}) {
		t.Errorf("presented key: got %+v, want the key of the server, %s", failed.Presented, presented.Fingerprint())
	}
	want := []RecordedKey{{Type: recorded.Type(), Fingerprint: recorded.Fingerprint(), Source: "the project file .starshift/known_hosts", Line: 2}}
	if !slices.Equal(failed.Recorded, want) {
		t.Errorf("recorded keys: got %+v, want %+v", failed.Recorded, want)
	}
	// The message names both fingerprints, the file and the line of the
	// recorded key and the two possible causes.
	for _, part := range []string{
		"presented the " + presented.Type() + " host key with the SHA-256 fingerprint " + presented.Fingerprint(),
		"which differs from every key recorded for it: the " + recorded.Type() + " key with the fingerprint " + recorded.Fingerprint() + " in the project file .starshift/known_hosts, line 2",
		"either the server was replaced or reinstalled, or the connection is intercepted",
	} {
		if !strings.Contains(e.Cause, part) {
			t.Errorf("cause: got %q, want %q in it", e.Cause, part)
		}
	}
	if len(e.Next) != 1 || e.Next[0].Command != "starshift server trust --servers web1 --replace" || !strings.Contains(e.Next[0].Action, "through a trusted channel") {
		t.Errorf("next action: got %+v, want the command that replaces the key and the fingerprint through a trusted channel", e.Next)
	}

	if got := link.accepted.Load(); got != 1 {
		t.Errorf("connection attempts that reached the server: got %d, want exactly 1", got)
	}
	if got, err := os.ReadFile(s.project.File()); err != nil || string(got) != content {
		t.Errorf("project file: got %q and the error %v, want it byte for byte unchanged", got, err)
	}
}

// Spec: HST-022
func (w *world) testRevokedHostKey(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	link, addresses := w.relayed(t)
	key := w.hostKey(t)
	content := recordLine(lookupName(addresses[0]), key, "web1") + "\n@revoked " + recordLine("*", key, "") + "\n"
	s := w.build(t, surroundings{addresses: addresses, knownHosts: &content})
	failed, e := s.refused(ctx, exit.SSHHostKeyRevoked)
	if failed.Presented.Fingerprint != key.Fingerprint() || !strings.Contains(e.Cause, key.Fingerprint()) {
		t.Errorf("error: got the presented key %+v and the cause %q, want the key of the server in both", failed.Presented, e.Cause)
	}
	if got := link.accepted.Load(); got != 1 {
		t.Errorf("connection attempts that reached the server: got %d, want exactly 1", got)
	}
}

// Spec: HST-022, HST-023, HST-026, HST-029
func (w *world) testFetchAndRecord(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	link, addresses := w.relayed(t)
	s := w.build(t, surroundings{addresses: addresses, noProjectFile: true})
	key := w.hostKey(t)
	name := lookupName(addresses[0])

	// The keys that the server offers are read without trusting one: the
	// result is the key that the test server holds, and nothing is
	// written.
	offer, err := s.dialer.FetchHostKeys(ctx, "web1")
	if err != nil {
		t.Fatalf("FetchHostKeys: got the error %v, want none", err)
	}
	if offer.Server != "web1" || offer.Name != name || !slices.Equal(offer.Keys, []HostKey{key}) {
		t.Fatalf("FetchHostKeys: got %+v, want the one key of the server under %s", offer, name)
	}
	if got := link.accepted.Load(); got != 3 {
		t.Errorf("connections of the fetch: got %d, want 3, one for each group of key types", got)
	}
	if got := names(t, s.root); len(got) != 0 {
		t.Errorf("project root after the fetch: got %v, want nothing written", got)
	}
	if got := names(t, s.dialer.runtime.Path()); !slices.Equal(got, []string{"ssh_config.web1"}) {
		t.Errorf("runtime directory after the fetch: got %v, want the generated file of the server only", got)
	}
	_, _ = s.refused(ctx, exit.SSHHostKeyUnknown)

	// A fingerprint that was obtained through a trusted channel, here from
	// the files of the test server, selects the key.
	trusted, ok := ParseFingerprint(key.Fingerprint())
	if !ok || !offer.Keys[0].Matches(trusted) {
		t.Fatalf("Matches: got false for the fingerprint of the server, want true")
	}
	if other, ok := ParseFingerprint(newHostKey(t).Fingerprint()); !ok || offer.Keys[0].Matches(other) {
		t.Fatalf("Matches: got true for the fingerprint of another key, want false")
	}

	// The confirmed key is recorded, and the server connects afterwards.
	changed, err := s.project.Add(ctx, offer.Name, offer.Keys, offer.Server)
	if err != nil || !changed {
		t.Fatalf("Add: got changed %t and the error %v, want a change", changed, err)
	}
	want := name + " " + w.server.HostKey + " web1\n"
	if got, err := os.ReadFile(s.project.File()); err != nil || string(got) != want {
		t.Errorf("project file: got %q and the error %v, want %q", got, err, want)
	}
	if got := names(t, filepath.Join(s.root, ".starshift")); !slices.Equal(got, []string{"known_hosts", "trust.lock"}) {
		t.Errorf("folder of the project: got %v, want the project file and the lock file", got)
	}
	connection := s.connect(ctx)
	if got, ok := connection.HostKey(); !ok || got.Fingerprint != key.Fingerprint() || got.Source != "the project file .starshift/known_hosts" || got.Line != 1 {
		t.Errorf("HostKey: got %+v and %t, want the key of the server from line 1 of the project file", got, ok)
	}
	if stdout, _, outcome := output(ctx, t, connection, remoteEcho, nil); stdout != "out\n" || outcome != nil {
		t.Errorf("session: got %q and %v, want \"out\\n\" and none", stdout, outcome)
	}
	if err := connection.Close(ctx); err != nil {
		t.Fatalf("Close: got the error %v, want none", err)
	}

	// Another key under the name is added only on request. With it
	// recorded in place of the key of the server, the server is refused
	// with both fingerprints; with the key of the server recorded again,
	// it connects.
	stale := newHostKey(t)
	var conflict *RecordedKeysError
	if _, err := s.project.Add(ctx, name, []HostKey{stale}, "web1"); !errors.As(err, &conflict) {
		t.Fatalf("Add of another key: got the error %v, want a RecordedKeysError", err)
	}
	if changed, err := s.project.Replace(ctx, name, []HostKey{stale}, "web1"); err != nil || !changed {
		t.Fatalf("Replace: got changed %t and the error %v, want a change", changed, err)
	}
	failed, e := s.refused(ctx, exit.SSHHostKeyChanged)
	if failed.Presented.Fingerprint != key.Fingerprint() || len(failed.Recorded) != 1 || failed.Recorded[0].Fingerprint != stale.Fingerprint() || failed.Recorded[0].Line != 1 {
		t.Errorf("HostKeyError: got the presented key %+v and the recorded keys %+v, want the key of the server and the recorded key in line 1", failed.Presented, failed.Recorded)
	}
	if !strings.Contains(e.Cause, key.Fingerprint()) || !strings.Contains(e.Cause, stale.Fingerprint()) {
		t.Errorf("cause: got %q, want both fingerprints", e.Cause)
	}
	if changed, err := s.project.Replace(ctx, offer.Name, offer.Keys, offer.Server); err != nil || !changed {
		t.Fatalf("Replace with the key of the server: got changed %t and the error %v, want a change", changed, err)
	}
	again := s.connect(ctx)
	if stdout, _, outcome := output(ctx, t, again, remoteEcho, nil); stdout != "out\n" || outcome != nil {
		t.Errorf("session after the key was recorded again: got %q and %v, want \"out\\n\" and none", stdout, outcome)
	}
}

// Spec: HST-010, HST-023
func (w *world) testIsolatedProfile(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	link, addresses := w.relayed(t)
	s := w.build(t, surroundings{settings: Settings{Profile: ProfileIsolated}, addresses: addresses, noProjectFile: true})

	// The known hosts file of the user holds the key of the server, and
	// the project holds none. The home directory is a folder of the test.
	content := recordLine(lookupName(addresses[0]), w.hostKey(t), "") + "\n"
	folder := filepath.Join(s.home, ".ssh")
	if err := os.Mkdir(folder, 0o700); err != nil {
		t.Fatalf("creating the folder of the user: %v", err)
	}
	file := filepath.Join(folder, "known_hosts")
	if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
		t.Fatalf("writing the known hosts file of the user: %v", err)
	}

	_, e := s.refused(ctx, exit.SSHHostKeyUnknown)
	if !strings.Contains(e.Cause, "none of the trust sources of the isolated profile holds it: the project file .starshift/known_hosts") || strings.Contains(e.Cause, "operator") {
		t.Errorf("cause: got %q, want the project file as the only trust source of the isolated profile", e.Cause)
	}
	if got := link.accepted.Load(); got != 1 {
		t.Errorf("connection attempts that reached the server: got %d, want exactly 1", got)
	}
	if got, err := os.ReadFile(file); err != nil || string(got) != content { //nolint:gosec // The file lies in a temporary directory of the test.
		t.Errorf("known hosts file of the user: got %q and the error %v, want it byte for byte unchanged", got, err)
	}
	if got := names(t, folder); !slices.Equal(got, []string{"known_hosts"}) {
		t.Errorf("folder of the user: got %v, want the one file as before", got)
	}
	if got := names(t, s.root); len(got) != 0 {
		t.Errorf("project root: got %v, want nothing written", got)
	}
}

// Spec: HST-028
func (w *world) testKnownHostsVariable(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	direct := w.direct()
	key := w.hostKey(t)
	// The value of the variable alone: the project has no file.
	variable := "# keys of the job\n" + recordLine(lookupName(direct[0]), key, "") + "\n"
	s := w.build(t, surroundings{addresses: direct, noProjectFile: true, variable: variable})
	connection := s.connect(ctx)

	want := VerifiedKey{PresentedKey: PresentedKey{Type: key.Type(), Fingerprint: key.Fingerprint()}, Source: "the variable STARSHIFT_KNOWN_HOSTS", Line: 2}
	if got, ok := connection.HostKey(); !ok || got != want {
		t.Errorf("HostKey: got %+v and %t, want %+v", got, ok, want)
	}
	if stdout, _, outcome := output(ctx, t, connection, remoteEcho, nil); stdout != "out\n" || outcome != nil {
		t.Errorf("session: got %q and %v, want \"out\\n\" and none", stdout, outcome)
	}
	// The value lies in the runtime directory and never in the project.
	file := filepath.Join(s.dialer.runtime.Path(), "known_hosts")
	if info, err := os.Stat(file); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("file of the variable: got %v and the error %v, want a file with the mode 0600 in the runtime directory", info, err)
	}
	if got := names(t, s.root); len(got) != 0 {
		t.Errorf("project root: got %v, want nothing written", got)
	}
}

// Spec: HST-026, HST-028
func (w *world) testKnownHostsVariableWithAnotherKey(t *testing.T) {
	t.Parallel()
	// A value that holds another key for the server is no trust in it.
	link, addresses := w.relayed(t)
	stale := newHostKey(t)
	s := w.build(t, surroundings{addresses: addresses, noProjectFile: true, variable: recordLine(lookupName(addresses[0]), stale, "") + "\n"})
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	failed, e := s.refused(ctx, exit.SSHHostKeyChanged)
	want := []RecordedKey{{Type: stale.Type(), Fingerprint: stale.Fingerprint(), Source: "the variable STARSHIFT_KNOWN_HOSTS", Line: 1}}
	// The second next action says that the value is corrected by hand.
	if !slices.Equal(failed.Recorded, want) || len(e.Next) != 2 {
		t.Errorf("error: got the recorded keys %+v and %d next actions, want %+v and 2 actions", failed.Recorded, len(e.Next), want)
	}
	if got := link.accepted.Load(); got != 1 {
		t.Errorf("connection attempts that reached the server: got %d, want exactly 1", got)
	}
}
