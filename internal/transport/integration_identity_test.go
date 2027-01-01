//go:build integration

package transport

import (
	"context"
	"fmt"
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

// passphrase protects the keys of the tests that need one. It is a text
// of the tests and opens nothing else.
const passphrase = "a passphrase of the tests"

// keys creates the identity files of a test in a folder of the test.
type keys struct {
	t      *testing.T
	folder string
	// private and public hold the key that the test server accepts.
	private []byte
	public  []byte
}

func (w *world) newKeys(t *testing.T) *keys {
	t.Helper()
	k := &keys{t: t, folder: t.TempDir()}
	var err error
	if k.private, err = os.ReadFile(w.server.IdentityFile); err != nil {
		t.Fatalf("reading the key of the test server: %v", err)
	}
	if k.public, err = os.ReadFile(w.server.IdentityFile + ".pub"); err != nil {
		t.Fatalf("reading the public key of the test server: %v", err)
	}
	return k
}

// write creates a file with the content and the modes and returns its
// path.
func (k *keys) write(name string, content []byte, mode os.FileMode) string {
	k.t.Helper()
	path := filepath.Join(k.folder, name)
	if err := os.WriteFile(path, content, 0o600); err != nil { //nolint:gosec // The file lies in a temporary directory of the test.
		k.t.Fatalf("writing the file %s: %v", name, err)
	}
	if err := os.Chmod(path, mode); err != nil {
		k.t.Fatalf("setting the modes of the file %s: %v", name, err)
	}
	return path
}

// keygen runs ssh-keygen with the arguments.
func (k *keys) keygen(arguments ...string) {
	k.t.Helper()
	generate := exec.CommandContext(context.Background(), "ssh-keygen", arguments...) //nolint:gosec // The program is a fixed name, and the paths lie in a temporary directory of the test.
	if out, err := generate.CombinedOutput(); err != nil {
		k.t.Fatalf("ssh-keygen: %v\n%s", err, out)
	}
}

// protected returns a copy of the key that the test server accepts, with
// a passphrase.
func (k *keys) protected(name string) string {
	k.t.Helper()
	path := k.write(name, k.private, 0o600)
	k.keygen("-q", "-p", "-P", "", "-N", passphrase, "-f", path)
	return path
}

// Spec: HST-020
func (w *world) testIdentityFiles(t *testing.T) {
	t.Parallel()
	k := w.newKeys(t)

	refused := filepath.Join(k.folder, "refused")
	k.keygen("-q", "-t", "ed25519", "-N", "", "-C", "", "-f", refused)
	refusedWithPassphrase := filepath.Join(k.folder, "refused with a passphrase")
	k.keygen("-q", "-t", "ed25519", "-N", passphrase, "-C", "", "-f", refusedWithPassphrase)
	// A key in PEM format with a passphrase holds no public part that the
	// client can read without the passphrase.
	sealed := filepath.Join(k.folder, "sealed")
	k.keygen("-q", "-t", "rsa", "-b", "3072", "-m", "PEM", "-N", passphrase, "-C", "", "-f", sealed)
	if err := os.Remove(sealed + ".pub"); err != nil {
		t.Fatalf("removing the public key: %v", err)
	}
	withPublicKey := k.protected("protected")
	k.write("protected.pub", k.public, 0o644)
	folder := filepath.Join(k.folder, "folder")
	if err := os.Mkdir(folder, 0o700); err != nil {
		t.Fatalf("creating a folder: %v", err)
	}
	link := filepath.Join(k.folder, "link")
	if err := os.Symlink(filepath.Join(k.folder, "nowhere"), link); err != nil {
		t.Fatalf("creating a link: %v", err)
	}

	tests := []struct {
		name     string
		identity string
		class    exit.Class
		code     exit.Code
		// cause holds a text of the cause.
		cause string
		// reached is the number of connections that reach the server.
		reached int64
		// needsAccount marks a test that the account root cannot make.
		needsAccount bool
	}{
		{
			name:     "key_that_the_server_refuses",
			identity: refused,
			class:    exit.Refused,
			code:     exit.SSHAuthentication,
			cause:    "the server accepted none of the identities",
			reached:  1,
		},
		{
			// The server refuses the key before the client needs its
			// private part.
			name:     "key_with_a_passphrase_that_the_server_refuses",
			identity: refusedWithPassphrase,
			class:    exit.Refused,
			code:     exit.SSHAuthentication,
			cause:    "the server accepted none of the identities",
			reached:  1,
		},
		{
			name:     "missing_file",
			identity: filepath.Join(k.folder, "missing"),
			class:    exit.InvalidConfiguration,
			code:     exit.ConfigInvalid,
			cause:    "no file has this path on the operator machine",
		},
		{
			name:     "link_to_no_file",
			identity: link,
			class:    exit.InvalidConfiguration,
			code:     exit.ConfigInvalid,
			cause:    "no file has this path on the operator machine",
		},
		{
			name:     "folder",
			identity: folder,
			class:    exit.Refused,
			code:     exit.SSHIdentityUnusable,
			cause:    "which is a directory and holds no private key",
		},
		{
			name:     "open_modes",
			identity: k.write("open", k.private, 0o644),
			class:    exit.Refused,
			code:     exit.SSHIdentityUnusable,
			cause:    "the file has the modes 0644, which give access to other accounts",
			reached:  1,
		},
		{
			name:     "modes_that_give_access_to_the_group",
			identity: k.write("group", k.private, 0o640),
			class:    exit.Refused,
			code:     exit.SSHIdentityUnusable,
			cause:    "the file has the modes 0640, which give access to other accounts",
			reached:  1,
		},
		{
			name:     "passphrase_and_no_agent",
			identity: k.protected("protected without a public key"),
			class:    exit.Refused,
			code:     exit.SSHIdentityUnusable,
			cause:    "the private key needs a passphrase, and the client asks no question",
			reached:  1,
		},
		{
			name:     "passphrase_and_no_agent_with_the_public_key_beside_the_file",
			identity: withPublicKey,
			class:    exit.Refused,
			code:     exit.SSHIdentityUnusable,
			cause:    "the private key needs a passphrase, and the client asks no question",
			reached:  1,
		},
		{
			name:     "passphrase_of_a_key_without_a_public_part",
			identity: sealed,
			class:    exit.Refused,
			code:     exit.SSHIdentityUnusable,
			cause:    "the private key needs a passphrase, and the client asks no question",
			reached:  1,
		},
		{
			name:     "no_private_key",
			identity: k.write("text", []byte("this file holds no key\n"), 0o600),
			class:    exit.Refused,
			code:     exit.SSHIdentityUnusable,
			cause:    "the client could not load a private key from the file",
			reached:  1,
		},
		{
			name:     "public_key_in_place_of_the_private_key",
			identity: k.write("public", k.public, 0o600),
			class:    exit.Refused,
			code:     exit.SSHIdentityUnusable,
			cause:    "the client could not load a private key from the file",
			reached:  1,
		},
		{
			name:         "file_that_the_account_may_not_read",
			identity:     k.write("unreadable", k.private, 0o000),
			class:        exit.Refused,
			code:         exit.SSHIdentityUnusable,
			cause:        "the account that runs starshift may not read the file",
			reached:      1,
			needsAccount: true,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if test.needsAccount && os.Geteuid() == 0 {
				t.Skip("the account root reads every file")
			}
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			relayed := startRelay(t, "tcp", "127.0.0.1:0", w.target())
			s := w.newSite(t, Settings{Profile: ProfileIsolated}, []address{{name: "web1", host: "127.0.0.1", port: relayed.port()}}, nil, test.identity)
			results := s.dialer.ConnectAll(ctx, []Target{{Server: "web1"}})
			if results[0].Connection != nil {
				s.note(results[0].Connection)
				t.Fatalf("ConnectAll: got a connection, want the error %s", test.code)
			}
			e := structured(t, results[0].Err)
			if e.Code != test.code || e.Class != test.class || e.Scope.Server != "web1" {
				t.Errorf("error: got the code %s, the class %d and the server %q, want %s, %d and web1\ncause: %s", e.Code, e.Class, e.Scope.Server, test.code, test.class, e.Cause)
			}
			if !strings.Contains(e.Cause, test.cause) {
				t.Errorf("cause: got %q, want %q in it", e.Cause, test.cause)
			}
			if test.code != exit.SSHAuthentication && !strings.Contains(e.Cause, fmt.Sprintf("%q", test.identity)) {
				t.Errorf("cause: got %q, want the path %q in it", e.Cause, test.identity)
			}
			if test.code == exit.SSHIdentityUnusable && test.reached > 0 {
				// The hop, the values of the connection and the profile.
				want := "the server web1, reached directly at 127.0.0.1 port " + strconv.Itoa(relayed.port()) + ","
				if !strings.Contains(e.Cause, want) || !strings.Contains(e.Cause, "isolated profile") || e.Observed != observedIdentity {
					t.Errorf("error: got the cause %q and the observed state %q, want %q, the isolated profile and %q", e.Cause, e.Observed, want, observedIdentity)
				}
			}
			// The passphrase is asked for nowhere and stands nowhere.
			for _, part := range []string{e.Message, e.Cause, e.Observed, e.Next[0].Action} {
				if strings.Contains(part, passphrase) {
					t.Errorf("error: got %q, want no passphrase in it", part)
				}
			}
			// Before a connection for a file that is missing or no file,
			// and never retried.
			if got := relayed.accepted.Load(); got != test.reached || int64(results[0].Attempts) != test.reached {
				t.Errorf("connections that reached the server: got %d, and %d attempts, want %d of each", got, results[0].Attempts, test.reached)
			}
			s.mu.Lock()
			defer s.mu.Unlock()
			if len(s.retries) != 0 || len(s.waits) != 0 {
				t.Errorf("retries: got %d and %d waits, want none", len(s.retries), len(s.waits))
			}
		})
	}
}

// Spec: HST-020
func (w *world) testEffectiveConfiguration(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	k := w.newKeys(t)
	// The client takes a space and "%" of the path literally.
	identity := k.write("deploy key 100%", k.private, 0o600)
	relayed := startRelay(t, "tcp", "127.0.0.1:0", w.target())
	s := w.newSite(t, Settings{Profile: ProfileIsolated}, []address{{name: "web1", host: "127.0.0.1", port: relayed.port()}}, nil, identity)
	server := s.dialer.configuration.servers["web1"]

	// What the client prints for the generated file: the one identity
	// file, as the file writes it, and nothing beside it.
	got, err := s.dialer.effective(ctx, server.own())
	if err != nil {
		t.Fatalf("effective configuration: got the error %v, want none", err)
	}
	if want := []string{strings.ReplaceAll(identity, "%", "%%")}; !slices.Equal(got.identityFiles, want) || len(got.certificateFiles) != 0 {
		t.Errorf("effective configuration: got the identity files %q and the certificate files %q, want %q and none", got.identityFiles, got.certificateFiles, want)
	}
	if got.hostName != "127.0.0.1" || got.port != strconv.Itoa(relayed.port()) {
		t.Errorf("effective configuration: got the address %q and the port %q, want 127.0.0.1 and %d", got.hostName, got.port, relayed.port())
	}
	if added := got.added(identity, s.home); len(added) != 0 {
		t.Errorf("added entries: got %+v, want none", added)
	}
	if err := s.dialer.CheckIdentity(ctx, "web1"); err != nil {
		t.Errorf("CheckIdentity: got the error %v, want none", err)
	}
	if reached := relayed.accepted.Load(); reached != 0 {
		t.Errorf("connections that reached the server: got %d, want none for the effective configuration", reached)
	}
	// The client reads the file with exactly that name.
	connection := s.connect(ctx)
	if stdout, _, outcome := output(ctx, t, connection, remoteEcho, nil); stdout != "out\n" || outcome != nil {
		t.Errorf("session: got %q and %v, want \"out\\n\" and none", stdout, outcome)
	}

	// The same file, followed by a section that adds entries as another
	// configuration file would. The file lies in a folder of the test, and
	// the client reads no other file.
	further := string(s.dialer.configuration.Content(server.Name)) +
		"\nMatch all\n" +
		"    IdentityFile ~/.ssh/other\n" +
		"    IdentityFile \"/keys/with a space/second 100%%\"\n" +
		"    IdentityFile none\n" +
		"    IdentityFile " + quoteArgument(literalPath(identity)) + "\n" +
		"    CertificateFile ~/.ssh/other-cert.pub\n"
	file := filepath.Join(t.TempDir(), "ssh_config")
	if err := os.WriteFile(FileOf(file, server.Name), []byte(further), 0o600); err != nil {
		t.Fatalf("writing the configuration file: %v", err)
	}
	generated := s.dialer.file
	s.dialer.file = file
	got, err = s.dialer.effective(ctx, server.own())
	s.dialer.file = generated
	if err != nil {
		t.Fatalf("effective configuration with further entries: got the error %v, want none", err)
	}
	added := got.added(identity, s.home)
	want := []addedEntry{
		{value: "~/.ssh/other"},
		{value: "/keys/with a space/second 100%%"},
		{certificate: true, value: "~/.ssh/other-cert.pub"},
	}
	if !slices.Equal(added, want) {
		t.Errorf("added entries: got %+v, want %+v", added, want)
	}
	e := identityConflict(server.own(), got, added)
	for _, part := range []string{"the server web1, reached directly at 127.0.0.1 port " + strconv.Itoa(relayed.port()) + ",", `the identity file "~/.ssh/other"`, `the certificate file "~/.ssh/other-cert.pub"`} {
		if !strings.Contains(e.Cause, part) {
			t.Errorf("cause of the conflict: got %q, want %q in it", e.Cause, part)
		}
	}
}
