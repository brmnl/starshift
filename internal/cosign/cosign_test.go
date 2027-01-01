package cosign

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

// The files of a stand-in, in the directory of the stand-in.
const (
	repliesFile = "replies.json"
	startsFile  = "starts.jsonl"
)

// standInHang is the longest time that a stand-in which gives no answer
// stays. Every test ends it long before.
const standInHang = 2 * time.Minute

// TestMain runs the tests. When the test binary was started under the
// name of cosign, it acts as a stand-in for the program: no test starts
// cosign and no test contacts a registry or a signing service.
func TestMain(m *testing.M) {
	if filepath.Base(os.Args[0]) == Program {
		standIn()
		return
	}
	m.Run()
}

// reply is what a stand-in does for one start, by its first argument.
type reply struct {
	Stdout string `json:"stdout"`
	Stderr string `json:"stderr"`
	Status int    `json:"status"`
	// Hang makes the stand-in stay until it is killed, without an answer.
	Hang bool `json:"hang"`
}

// started is how a stand-in was started.
type started struct {
	Args []string `json:"args"`
	Env  []string `json:"env"`
}

// standIn acts as cosign. It records how it was started in its own
// directory and answers from the file beside it, which holds a reply for
// each first argument.
func standIn() {
	directory, err := os.OpenRoot(filepath.Dir(os.Args[0]))
	if err != nil {
		panic(err)
	}
	record, err := json.Marshal(started{Args: os.Args[1:], Env: os.Environ()})
	if err != nil {
		panic(err)
	}
	starts, err := directory.OpenFile(startsFile, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		panic(err)
	}
	if _, err := starts.Write(append(record, '\n')); err != nil {
		panic(err)
	}
	if err := starts.Close(); err != nil {
		panic(err)
	}
	data, err := directory.ReadFile(repliesFile)
	if err != nil {
		panic(err)
	}
	replies := map[string]reply{}
	if err := json.Unmarshal(data, &replies); err != nil {
		panic(err)
	}
	first := ""
	if len(os.Args) > 1 {
		first = os.Args[1]
	}
	r, known := replies[first]
	if !known {
		r = reply{Stderr: "the stand-in has no reply for these arguments\n", Status: 64}
	}
	if r.Hang {
		time.Sleep(standInHang)
		syscall.Exit(70)
	}
	if _, err := os.Stdout.WriteString(r.Stdout); err != nil {
		panic(err)
	}
	if _, err := os.Stderr.WriteString(r.Stderr); err != nil {
		panic(err)
	}
	syscall.Exit(r.Status)
}

// fake is a folder with a stand-in for cosign and a Verifier whose search
// path holds that folder alone.
type fake struct {
	t        *testing.T
	folder   string
	verifier *Verifier
}

// newFake places a stand-in that answers with the replies.
func newFake(t *testing.T, replies map[string]reply, timeout time.Duration) *fake {
	t.Helper()
	f := &fake{t: t, folder: t.TempDir()}
	data, err := json.Marshal(replies)
	if err != nil {
		t.Fatalf("encode the replies: got error %v, want none", err)
	}
	if err := os.WriteFile(filepath.Join(f.folder, repliesFile), data, 0o600); err != nil {
		t.Fatalf("write the replies: got error %v, want none", err)
	}
	binary, err := os.Executable()
	if err != nil {
		t.Fatalf("find the test binary: got error %v, want none", err)
	}
	if err := os.Symlink(binary, filepath.Join(f.folder, Program)); err != nil {
		t.Fatalf("place the stand-in: got error %v, want none", err)
	}
	variables := map[string]string{"PATH": "relative:" + f.folder, "HOME": t.TempDir(), "SECRET_TOKEN": "kept-away", "HTTPS_PROXY": "http://proxy.test:3128"}
	f.verifier = New(NewEnvironment(func(name string) string { return variables[name] }), timeout)
	return f
}

// starts returns how the stand-in was started, in order.
func (f *fake) starts() []started {
	f.t.Helper()
	data, err := os.ReadFile(filepath.Join(f.folder, startsFile))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		f.t.Fatalf("read the starts: got error %v, want none", err)
	}
	var starts []started
	for line := range strings.Lines(string(data)) {
		var start started
		if err := json.Unmarshal([]byte(line), &start); err != nil {
			f.t.Fatalf("decode a start: got error %v, want none", err)
		}
		starts = append(starts, start)
	}
	return starts
}

const reference = "ghcr.io/brmnl/starshift-ingress@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

// versionOf returns the answer of "cosign version --json" for a version.
func versionOf(version string) reply {
	return reply{Stdout: "{\n  \"gitVersion\": \"" + version + "\",\n  \"gitCommit\": \"0123\"\n}\n"}
}

// The signature is verified with the identity and the issuer of the image
// workflow, for the reference with its digest, with "--" before it, and
// only a status 0 of a supported version confirms it.
//
// Spec: ING-002, DST-043
func TestVerify(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		replies map[string]reply
		// want is a part of the error, or empty for a confirmed signature.
		want string
		// starts is the number of starts of the program.
		starts int
	}{
		{"confirmed", map[string]reply{"version": versionOf("v3.1.7"), "verify": {Stdout: "[{\"critical\":{}}]\n", Stderr: "Verification for ... --\nThe following checks were performed\n"}}, "", 2},
		{"confirmed by a release candidate", map[string]reply{"version": versionOf("v3.0.0-rc.1"), "verify": {}}, "", 2},
		{"not confirmed", map[string]reply{"version": versionOf("v3.1.7"), "verify": {Stderr: "Error: no matching signatures: none of the expected identities matched\nmain.go:69: error during command execution\n", Status: 1}}, "cosign verify ended with the status 1: \"Error: no matching signatures: none of the expected identities matched; main.go:69: error during command execution\"", 2},
		{"too old", map[string]reply{"version": versionOf("v2.6.6"), "verify": {}}, "cosign v2.6.6 is older than 3.0.0", 1},
		{"version not readable", map[string]reply{"version": {Stdout: "GitVersion: devel\n"}, "verify": {}}, "the version of cosign could not be read", 1},
		{"version without numbers", map[string]reply{"version": versionOf("devel"), "verify": {}}, "the version \"devel\" of cosign could not be read", 1},
		{"version fails", map[string]reply{"version": {Stderr: "unknown flag: --json\n", Status: 1}}, "cosign version ended with the status 1: \"unknown flag: --json\"", 1},
		{"no answer in time", map[string]reply{"version": versionOf("v3.1.7"), "verify": {Hang: true}}, "cosign verify gave no answer within 2s", 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newFake(t, tt.replies, 2*time.Second)
			err := f.verifier.Verify(t.Context(), reference)
			var refused *NotConfirmedError
			switch {
			case tt.want == "" && err != nil:
				t.Fatalf("Verify: got error %v, want none", err)
			case tt.want != "" && (!errors.As(err, &refused) || !strings.Contains(err.Error(), tt.want)):
				t.Fatalf("Verify: got error %v, want a *NotConfirmedError with %q", err, tt.want)
			}
			starts := f.starts()
			if len(starts) != tt.starts {
				t.Fatalf("starts: got %d, want %d", len(starts), tt.starts)
			}
			if want := []string{"version", "--json"}; !slices.Equal(starts[0].Args, want) {
				t.Errorf("first start: got %q, want %q", starts[0].Args, want)
			}
			if tt.starts > 1 {
				want := []string{"verify", "--certificate-identity", Identity, "--certificate-oidc-issuer", Issuer, "--", reference}
				if !slices.Equal(starts[1].Args, want) {
					t.Errorf("verification: got %q, want %q", starts[1].Args, want)
				}
			}
			for _, variable := range starts[0].Env {
				if strings.HasPrefix(variable, "SECRET_TOKEN=") {
					t.Errorf("environment: got %q, want no variable that the package does not pass", variable)
				}
			}
			if !slices.Contains(starts[0].Env, "PATH="+f.folder) || !slices.Contains(starts[0].Env, "HTTPS_PROXY=http://proxy.test:3128") {
				t.Errorf("environment: got %q, want PATH with the absolute entries alone and the proxy", starts[0].Env)
			}
		})
	}
}

// A reference without a digest is never given to the program, and a
// search path without cosign is ErrNotFound.
//
// Spec: ING-002, SEC-016
func TestVerify_Refusals(t *testing.T) {
	t.Parallel()
	f := newFake(t, map[string]reply{"version": versionOf("v3.1.7"), "verify": {}}, 2*time.Second)
	for _, asked := range []string{"ghcr.io/brmnl/starshift-ingress:line-1", "--output-file=/tmp/x@sha256:" + strings.Repeat("a", 64), "x@sha256:abc"} {
		var refused *NotConfirmedError
		if err := f.verifier.Verify(t.Context(), asked); !errors.As(err, &refused) {
			t.Errorf("Verify(%q): got error %v, want a *NotConfirmedError", asked, err)
		}
	}
	if starts := f.starts(); len(starts) != 0 {
		t.Errorf("starts: got %d, want none", len(starts))
	}
	none := New(NewEnvironment(func(name string) string {
		if name == "PATH" {
			return t.TempDir()
		}
		return ""
	}), 0)
	if _, found := none.Path(); found {
		t.Errorf("Path: got a program, want none")
	}
	if err := none.Verify(t.Context(), reference); !errors.Is(err, ErrNotFound) {
		t.Errorf("Verify: got error %v, want ErrNotFound", err)
	}
	if path, found := f.verifier.Path(); !found || path != filepath.Join(f.folder, Program) {
		t.Errorf("Path: got %q, %t, want the stand-in", path, found)
	}
}

// An end that the caller asks for is told from the time limit.
//
// Spec: ING-002
func TestVerify_EndedByTheCaller(t *testing.T) {
	t.Parallel()
	f := newFake(t, map[string]reply{"version": {Hang: true}}, time.Minute)
	ctx, cancel := context.WithCancelCause(t.Context())
	errEnded := errors.New("ended by the test")
	time.AfterFunc(200*time.Millisecond, func() { cancel(errEnded) })
	err := f.verifier.Verify(ctx, reference)
	var refused *NotConfirmedError
	if !errors.Is(err, errEnded) || errors.As(err, &refused) {
		t.Fatalf("Verify: got error %v, want the cause of the caller", err)
	}
}
