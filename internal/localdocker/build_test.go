package localdocker

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/brmnl/starshift/internal/secret"
)

// builtDigest is the image ID of the builds of the tests.
const builtDigest = "sha256:4444444444444444444444444444444444444444444444444444444444444444"

// lockedBuffer is a buffer that the two output streams of a process may
// write at the same time.
type lockedBuffer struct {
	mu   sync.Mutex
	data bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.data.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.data.String()
}

// buildRequestOf returns a build request of a test whose metadata file
// lies in a folder of the test and already holds the image ID: the
// stand-in writes no metadata file.
func buildRequestOf(t *testing.T, secrets []BuildSecret) BuildRequest {
	t.Helper()
	folder := t.TempDir()
	metadata := filepath.Join(folder, "build.json")
	document := `{"containerimage.digest":"` + builtDigest + `","containerimage.config.digest":"` + builtDigest + `"}`
	if err := os.WriteFile(metadata, []byte(document), 0o600); err != nil {
		t.Fatalf("write the metadata file: got error %v, want none", err)
	}
	return BuildRequest{
		Context:    filepath.Join(folder, "context"),
		Dockerfile: filepath.Join(folder, "context", "Dockerfile"),
		Platforms:  []string{"linux/amd64"},
		Tag:        "shop/app:1.4.0",
		Metadata:   metadata,
		Secrets:    secrets,
	}
}

// A build secret reaches the docker program in its environment, under a
// variable of its own, and the argument list names only the identifier
// and the variable (cases IMG-014-2, IMG-014-3). No variable of the
// environment of starshift other than those that the program always
// receives reaches it.
//
// Spec: IMG-014, IMG-023, SCT-030
func TestClient_Build_Secrets(t *testing.T) {
	const first = "npm-token-value-7f3a9c"
	const second = "key-value-0b1d2e"
	secrets := []BuildSecret{
		{Name: "npm_token", Sealed: secret.New([]byte(first))},
		{Name: "signing_key", Sealed: secret.New([]byte(second))},
	}
	request := buildRequestOf(t, secrets)
	arguments := request.arguments()
	f := newFake(t, map[string]reply{strings.Join(arguments, " "): {Stderr: "#1 DONE 0.1s\n"}}, 0)
	shown := &lockedBuffer{}
	request.Output = shown
	id, err := f.client.Build(context.Background(), request, StoreContainerd)
	if err != nil || id != builtDigest {
		t.Fatalf("Build: got %q and error %v, want %s and none", id, err, builtDigest)
	}
	starts := f.starts()
	if len(starts) != 1 {
		t.Fatalf("starts: got %d, want one", len(starts))
	}
	start := starts[0]
	for _, want := range [][]string{
		{"--secret", "id=npm_token,env=STARSHIFT_BUILD_SECRET_npm_token"},
		{"--secret", "id=signing_key,env=STARSHIFT_BUILD_SECRET_signing_key"},
	} {
		if !slices.ContainsFunc(start.Args, func(a string) bool { return a == want[1] }) || !slices.Contains(start.Args, want[0]) {
			t.Errorf("arguments: got %q, want %q", start.Args, want)
		}
	}
	for _, argument := range start.Args {
		if strings.Contains(argument, first) || strings.Contains(argument, second) {
			t.Errorf("argument %q: got a value of a build secret, want none in the argument list", argument)
		}
	}
	if start.Args[len(start.Args)-2] != "--" || start.Args[len(start.Args)-1] != request.Context {
		t.Errorf("arguments: got %q, want the context as the one operand after --", start.Args)
	}
	for _, want := range []string{"STARSHIFT_BUILD_SECRET_npm_token=" + first, "STARSHIFT_BUILD_SECRET_signing_key=" + second} {
		if !slices.Contains(start.Env, want) {
			t.Errorf("environment: got no variable %s", strings.SplitN(want, "=", 2)[0])
		}
	}
	for _, variable := range start.Env {
		name, _, _ := strings.Cut(variable, "=")
		if strings.HasPrefix(name, "STARSHIFT_") && !strings.HasPrefix(name, secretVariablePrefix) {
			t.Errorf("environment: got the variable %s of starshift, want only the variables of the build secrets", name)
		}
	}
	if !strings.Contains(shown.String(), "#1 DONE") {
		t.Errorf("output: got %q, want what the build printed", shown.String())
	}
}

// A build without build secrets passes no option --secret and no
// variable of a secret.
//
// Spec: IMG-014
func TestClient_Build_NoSecrets(t *testing.T) {
	request := buildRequestOf(t, nil)
	f := newFake(t, map[string]reply{strings.Join(request.arguments(), " "): {}}, 0)
	if _, err := f.client.Build(context.Background(), request, StoreClassic); err != nil {
		t.Fatalf("Build: got error %v, want none", err)
	}
	start := f.starts()[0]
	if slices.Contains(start.Args, "--secret") {
		t.Errorf("arguments: got %q, want no --secret", start.Args)
	}
	for _, variable := range start.Env {
		if strings.HasPrefix(variable, secretVariablePrefix) {
			t.Errorf("environment: got %q, want no variable of a build secret", variable)
		}
	}
}
