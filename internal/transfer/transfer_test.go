package transfer

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/brmnl/starshift/internal/localdocker"
)

// The values of the tests.
const (
	testImage     = "registry@sha256:1111111111111111111111111111111111111111111111111111111111111111"
	testOperation = "0123456789abcdef0123456789abcdef"
	imageID       = "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	pushedDigest  = "sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	otherDigest   = "sha256:cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"
)

// errInjected is the error of a call of the fake that was chosen to fail.
var errInjected = errors.New("injected failure")

// tarFile is a file of an archive that the fake received.
type tarFile struct {
	mode     int64
	typeflag byte
	content  string
}

// copied is one CopyInto that the fake received.
type copied struct {
	container string
	directory string
	// names holds the names of the files in the order of the archive.
	names []string
	files map[string]tarFile
}

// pushed is one Push that the fake received.
type pushed struct {
	tag, config, context string
}

// fakeDocker stands in for the docker program of the operator machine. It
// records each call and fails the calls of the method named in failOn.
type fakeDocker struct {
	t *testing.T
	// failOn names the method whose calls fail with errInjected.
	failOn string
	// digest is what Push reports.
	digest string
	// current is what CurrentContext reports, and contexts what Contexts
	// returns.
	current  string
	contexts string

	// runtime is the runtime directory of the invocation, and marked
	// states that it held the marker of the operation when the container
	// was created.
	runtime string
	marked  bool
	// recorded is the content of the marker when the image was tagged.
	recorded string

	calls   []string
	spec    localdocker.RegistryContainer
	copies  []copied
	pushes  []pushed
	removal []error
}

// newDocker returns a fake whose push reports pushedDigest and whose
// context is the default one.
func newDocker(t *testing.T) *fakeDocker {
	t.Helper()
	return &fakeDocker{t: t, digest: pushedDigest, current: defaultContext, contexts: "/home/operator/.docker/contexts"}
}

// call records a call and returns its error.
func (d *fakeDocker) call(method string, arguments ...string) error {
	d.calls = append(d.calls, strings.Join(append([]string{method}, arguments...), " "))
	if d.failOn == method {
		return errInjected
	}
	return nil
}

func (d *fakeDocker) ProvideImage(_ context.Context, reference string) error {
	return d.call("ProvideImage", reference)
}

func (d *fakeDocker) CreateRegistry(_ context.Context, spec localdocker.RegistryContainer) error {
	d.spec = spec
	if d.runtime != "" {
		_, err := os.Stat(filepath.Join(d.runtime, "transfer-"+spec.Operation))
		d.marked = err == nil
	}
	return d.call("CreateRegistry", spec.Name)
}

func (d *fakeDocker) CopyInto(_ context.Context, container, directory string, archive io.Reader) error {
	c := copied{container: container, directory: directory, files: map[string]tarFile{}}
	reader := tar.NewReader(archive)
	for {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			d.t.Errorf("CopyInto: read the archive: got error %v, want none", err)
			break
		}
		content, err := io.ReadAll(reader)
		if err != nil {
			d.t.Errorf("CopyInto: read %s of the archive: got error %v, want none", header.Name, err)
		}
		c.names = append(c.names, header.Name)
		c.files[header.Name] = tarFile{mode: header.Mode, typeflag: header.Typeflag, content: string(content)}
	}
	d.copies = append(d.copies, c)
	return d.call("CopyInto", container, directory)
}

func (d *fakeDocker) StartContainer(_ context.Context, container string) error {
	return d.call("StartContainer", container)
}

func (d *fakeDocker) RestartContainer(_ context.Context, container string) error {
	return d.call("RestartContainer", container)
}

func (d *fakeDocker) RemoveContainer(ctx context.Context, container string) error {
	d.removal = append(d.removal, ctx.Err())
	return d.call("RemoveContainer", container)
}

func (d *fakeDocker) TagImage(_ context.Context, image, tag string) error {
	if d.runtime != "" {
		content, _ := os.ReadFile(filepath.Join(d.runtime, "transfer-"+testOperation))
		d.recorded = string(content)
	}
	return d.call("TagImage", image, tag)
}

func (d *fakeDocker) Untag(_ context.Context, tag string) error {
	return d.call("Untag", tag)
}

func (d *fakeDocker) Push(_ context.Context, tag, config, context string) (string, error) {
	d.pushes = append(d.pushes, pushed{tag: tag, config: config, context: context})
	if err := d.call("Push", tag); err != nil {
		return "", err
	}
	return d.digest, nil
}

func (d *fakeDocker) CurrentContext(context.Context) (string, error) {
	if err := d.call("CurrentContext"); err != nil {
		return "", err
	}
	return d.current, nil
}

func (d *fakeDocker) Contexts() string {
	return d.contexts
}

// count returns how often a method was called.
func (d *fakeDocker) count(method string) int {
	n := 0
	for _, c := range d.calls {
		if c == method || strings.HasPrefix(c, method+" ") {
			n++
		}
	}
	return n
}

// manifest is the answer of the fake registry to a request for a
// manifest.
type manifest struct {
	status int
	digest string
	body   string
}

// fakeRegistry stands in for the registry on 127.0.0.1: it refuses every
// request without a credential of the user starshift with 401 and a
// challenge, and answers the others from its settings.
type fakeRegistry struct {
	port int

	mu sync.Mutex
	// open makes it answer /v2/ without a credential with 200.
	open bool
	// challenge is the header WWW-Authenticate of a refusal.
	challenge string
	// unready is the number of requests for /v2/ that are still answered
	// with 503.
	unready int
	// probe is the status of an upload; zero stands for 405.
	probe int
	// manifests holds the answers by the path of the request.
	manifests map[string]manifest
	// password is the password of the last request with a credential.
	password []byte
	// requests holds each request as "<method> <path> <with|without>".
	requests []string
	// accept is the header Accept of the last request for a manifest.
	accept string
}

// newRegistry starts a fake registry on a free port of 127.0.0.1.
func newRegistry(t *testing.T) *fakeRegistry {
	t.Helper()
	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp4", Address+":0")
	if err != nil {
		t.Skipf("no listener on %s: %v", Address, err)
	}
	r := &fakeRegistry{
		port:      listener.Addr().(*net.TCPAddr).Port,
		challenge: `Basic realm="starshift"`,
		manifests: map[string]manifest{},
	}
	server := httptest.NewUnstartedServer(http.HandlerFunc(r.serve))
	if err := server.Listener.Close(); err != nil {
		t.Fatalf("close the listener of the server: %v", err)
	}
	server.Listener = listener
	server.Start()
	t.Cleanup(server.Close)
	return r
}

func (r *fakeRegistry) serve(w http.ResponseWriter, request *http.Request) {
	r.mu.Lock()
	defer r.mu.Unlock()
	user, password, authorised := request.BasicAuth()
	authorised = authorised && user == username && password != ""
	with := "without"
	if authorised {
		with = "with"
		r.password = []byte(password)
	}
	r.requests = append(r.requests, request.Method+" "+request.URL.Path+" "+with)
	if request.URL.Path == "/v2/" && r.unready > 0 {
		r.unready--
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	if request.URL.Path == "/v2/" && r.open {
		w.WriteHeader(http.StatusOK)
		return
	}
	if !authorised {
		if r.challenge != "" {
			w.Header().Set("WWW-Authenticate", r.challenge)
		}
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	switch {
	case request.URL.Path == "/v2/":
		w.WriteHeader(http.StatusOK)
	case request.Method == http.MethodPost && request.URL.Path == "/v2/"+probeRepository+"/blobs/uploads/":
		status := r.probe
		if status == 0 {
			status = http.StatusMethodNotAllowed
		}
		w.WriteHeader(status)
	case strings.Contains(request.URL.Path, "/manifests/"):
		r.accept = request.Header.Get("Accept")
		answer, known := r.manifests[request.URL.Path]
		if !known {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if answer.digest != "" {
			w.Header().Set("Docker-Content-Digest", answer.digest)
		}
		w.WriteHeader(answer.status)
		_, _ = io.WriteString(w, answer.body)
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

// set changes the settings of the fake under its lock.
func (r *fakeRegistry) set(change func(r *fakeRegistry)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	change(r)
}

// seen returns the requests so far and the password of the last request
// with a credential.
func (r *fakeRegistry) seen() ([]string, []byte) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.requests...), append([]byte(nil), r.password...)
}

// holds makes the fake hold an image app:1.0 under a digest, whose
// manifest names a configuration, and whose tag names tagged.
func (r *fakeRegistry) holds(digest, config, tagged string) {
	r.set(func(r *fakeRegistry) { r.hold(digest, config, tagged) })
}

// hold is holds for a caller that has the lock.
func (r *fakeRegistry) hold(digest, config, tagged string) {
	r.manifests["/v2/app/manifests/"+digest] = manifest{
		status: http.StatusOK,
		digest: digest,
		body:   `{"schemaVersion":2,"mediaType":"` + mediaOCIManifest + `","config":{"mediaType":"application/vnd.oci.image.config.v1+json","digest":"` + config + `","size":1}}`,
	}
	r.manifests["/v2/app/manifests/1.0"] = manifest{status: http.StatusOK, digest: tagged}
}

// settingsOf returns the settings of a local registry on the port of the
// fake registry, with a runtime directory of the test.
func settingsOf(t *testing.T, r *fakeRegistry) Settings {
	t.Helper()
	return Settings{Image: testImage, Port: r.port, Operation: testOperation, Runtime: t.TempDir()}
}

// start starts a local registry and fails the test on an error.
func start(t *testing.T, d *fakeDocker, r *fakeRegistry) *LocalRegistry {
	t.Helper()
	registry, err := Start(t.Context(), d, settingsOf(t, r))
	if err != nil {
		t.Fatalf("Start: got error %v, want none", err)
	}
	return registry
}

// wantError fails the test unless err is an *Error.
func wantError(t *testing.T, what string, err error) *Error {
	t.Helper()
	var failure *Error
	if !errors.As(err, &failure) {
		t.Fatalf("%s: got error %v, want an *Error", what, err)
	}
	return failure
}

// Start creates the container of the operation with its label, its port
// on 127.0.0.1 and the image, copies the configuration file and the
// htpasswd entry of a random credential into it, starts it and returns
// once the registry refuses a request without the credential and answers
// one with it. The entry is the bcrypt hash of the credential with the
// lowest cost, and the configuration is not in read-only mode.
//
// Spec: IMG-033
func TestStart(t *testing.T) {
	t.Parallel()
	d, r := newDocker(t), newRegistry(t)
	r.set(func(r *fakeRegistry) { r.unready = 2 })
	registry := start(t, d, r)

	name := "starshift-transfer-" + testOperation
	wantCalls := []string{"ProvideImage " + testImage, "CreateRegistry " + name, "CopyInto " + name + " /etc/distribution", "StartContainer " + name}
	if !reflect.DeepEqual(d.calls, wantCalls) {
		t.Errorf("calls:\n got %q\nwant %q", d.calls, wantCalls)
	}
	wantSpec := localdocker.RegistryContainer{Name: name, Image: testImage, Operation: testOperation, Port: r.port, ContainerPort: 5000}
	if d.spec != wantSpec {
		t.Errorf("CreateRegistry: got %+v, want %+v", d.spec, wantSpec)
	}
	if got, want := registry.Registry(), "127.0.0.1:"+strconv.Itoa(r.port); got != want {
		t.Errorf("Registry: got %q, want %q", got, want)
	}
	if registry.Port() != r.port {
		t.Errorf("Port: got %d, want %d", registry.Port(), r.port)
	}

	if len(d.copies) != 1 {
		t.Fatalf("copies: got %d, want 1", len(d.copies))
	}
	archive := d.copies[0]
	if want := []string{"config.yml", "htpasswd"}; !reflect.DeepEqual(archive.names, want) {
		t.Fatalf("files of the archive: got %q, want %q", archive.names, want)
	}
	for _, name := range archive.names {
		if file := archive.files[name]; file.mode != 0o600 || file.typeflag != tar.TypeReg {
			t.Errorf("file %s of the archive: got the mode %o and the type %q, want a regular file with the mode 600", name, file.mode, file.typeflag)
		}
	}
	config := archive.files["config.yml"].content
	for _, want := range []string{"readonly:\n      enabled: false\n", "addr: :5000\n", "htpasswd:\n    realm: starshift\n    path: /etc/distribution/htpasswd\n", "delete:\n    enabled: false\n"} {
		if !strings.Contains(config, want) {
			t.Errorf("config.yml: got %q, want it to hold %q", config, want)
		}
	}

	user, credential := registry.Credentials()
	if user != "starshift" || credential.IsZero() {
		t.Fatalf("Credentials: got the user %q and a credential of %d bytes, want starshift and a credential", user, len(credential.Reveal()))
	}
	if got := len(credential.Reveal()); got != 43 {
		t.Errorf("credential: got %d characters, want 43, the base-64 form of 32 bytes", got)
	}
	entry := archive.files["htpasswd"].content
	hash, found := strings.CutPrefix(entry, "starshift:")
	hash, ended := strings.CutSuffix(hash, "\n")
	if !found || !ended || strings.Contains(hash, "\n") || !strings.HasPrefix(hash, "$2a$04$") || len(hash) != 60 {
		t.Fatalf("htpasswd: got an entry of %d bytes, want one line starshift:$2a$04$ with a hash of 60 characters", len(entry))
	}
	if err := bcrypt.CompareHashAndPassword([]byte(hash), credential.Reveal()); err != nil {
		t.Errorf("htpasswd: got a hash that does not match the credential (%v), want the bcrypt hash of the credential", err)
	}

	requests, password := r.seen()
	if !bytes.Equal(password, credential.Reveal()) {
		t.Error("registry: got a request with another password, want the credential of Credentials")
	}
	wantRequests := []string{"GET /v2/ without", "GET /v2/ without", "GET /v2/ without", "GET /v2/ with"}
	if !reflect.DeepEqual(requests, wantRequests) {
		t.Errorf("requests to the registry:\n got %q\nwant %q", requests, wantRequests)
	}
	if err := registry.Close(t.Context()); err != nil {
		t.Errorf("Close: got error %v, want none", err)
	}
}

// Two invocations get two different credentials.
//
// Spec: IMG-033
func TestStart_CredentialOfEachInvocation(t *testing.T) {
	t.Parallel()
	r := newRegistry(t)
	first, second := start(t, newDocker(t), r), start(t, newDocker(t), r)
	_, a := first.Credentials()
	_, b := second.Credentials()
	if a.Equal(b) {
		t.Error("Credentials: got the same credential twice, want one of its own for each start")
	}
}

// A registry that answers a request without the credential is not used:
// Start fails at once, sends no request with the credential, and removes
// the container.
//
// Spec: IMG-033, IMG-037
func TestStart_RegistryWithoutAccessControl(t *testing.T) {
	t.Parallel()
	d, r := newDocker(t), newRegistry(t)
	r.set(func(r *fakeRegistry) { r.open = true })
	registry, err := Start(t.Context(), d, settingsOf(t, r))
	if registry != nil {
		t.Error("Start: got a registry, want none")
	}
	if failure := wantError(t, "Start", err); failure.Step != "wait for the registry" {
		t.Errorf("Start: got the step %q, want %q", failure.Step, "wait for the registry")
	}
	if d.count("RemoveContainer") != 1 {
		t.Errorf("RemoveContainer: got %d calls, want 1", d.count("RemoveContainer"))
	}
	requests, _ := r.seen()
	if want := []string{"GET /v2/ without"}; !reflect.DeepEqual(requests, want) {
		t.Errorf("requests to the registry: got %q, want %q", requests, want)
	}
}

// A step of Start that fails leaves no container: the container is
// removed once it was created, and the error is an *Error. The removal
// runs also when the caller has ended the wait.
//
// Spec: IMG-037
func TestStart_Failures(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		failOn  string
		step    string
		removed int
	}{
		{name: "provide_the_image", failOn: "ProvideImage", step: "provide the image " + testImage, removed: 0},
		{name: "create", failOn: "CreateRegistry", step: "create the container starshift-transfer-" + testOperation, removed: 1},
		{name: "copy", failOn: "CopyInto", step: "copy the configuration into the container", removed: 1},
		{name: "start", failOn: "StartContainer", step: "start the container", removed: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			d, r := newDocker(t), newRegistry(t)
			d.failOn = tt.failOn
			registry, err := Start(t.Context(), d, settingsOf(t, r))
			if registry != nil {
				t.Error("Start: got a registry, want none")
			}
			failure := wantError(t, "Start", err)
			if failure.Step != tt.step || !errors.Is(err, errInjected) {
				t.Errorf("Start: got the step %q and the error %v, want the step %q and the injected error", failure.Step, err, tt.step)
			}
			if got := d.count("RemoveContainer"); got != tt.removed {
				t.Errorf("RemoveContainer: got %d calls, want %d", got, tt.removed)
			}
			if requests, _ := r.seen(); len(requests) != 0 {
				t.Errorf("requests to the registry: got %q, want none", requests)
			}
		})
	}
	t.Run("wait_ended_by_the_caller", func(t *testing.T) {
		t.Parallel()
		d, r := newDocker(t), newRegistry(t)
		// A refusal without the challenge of the access controller is not
		// the registry: Start waits for it until ctx ends.
		r.set(func(r *fakeRegistry) { r.challenge = "" })
		ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
		defer cancel()
		_, err := Start(ctx, d, settingsOf(t, r))
		_ = wantError(t, "Start", err)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("Start: got %v, want an error that wraps the end of ctx", err)
		}
		if !reflect.DeepEqual(d.removal, []error{nil}) {
			t.Errorf("RemoveContainer: got calls with the context errors %v, want one call with a context that has not ended", d.removal)
		}
	})
}

// Push tags the image for the local registry, pushes it with the
// temporary Docker configuration directory and the context of the
// operator, removes the tag again and confirms through the registry that
// it holds the digest, that the version tag names it and that its
// manifest names the configuration of the image ID. It returns the
// reference by digest on 127.0.0.1.
//
// Spec: IMG-026
func TestPush(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		digest string
		config string
	}{
		// With the classic image store the image ID is the digest of the
		// configuration that the manifest names.
		{name: "classic_image_store", digest: pushedDigest, config: imageID},
		// With the containerd image store the image ID is the digest.
		{name: "containerd_image_store", digest: imageID, config: otherDigest},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			d, r := newDocker(t), newRegistry(t)
			d.digest = tt.digest
			r.holds(tt.digest, tt.config, tt.digest)
			registry := start(t, d, r)
			d.calls = nil

			got, err := registry.Push(t.Context(), imageID, "app", "1.0")
			if err != nil {
				t.Fatalf("Push: got error %v, want none", err)
			}
			address := "127.0.0.1:" + strconv.Itoa(r.port)
			want := Pushed{Digest: tt.digest, Reference: address + "/app@" + tt.digest}
			if got != want {
				t.Errorf("Push: got %+v, want %+v", got, want)
			}
			tag := address + "/app:1.0"
			wantCalls := []string{"CurrentContext", "TagImage " + imageID + " " + tag, "Push " + tag, "Untag " + tag}
			if !reflect.DeepEqual(d.calls, wantCalls) {
				t.Errorf("calls:\n got %q\nwant %q", d.calls, wantCalls)
			}
			if len(d.pushes) != 1 || d.pushes[0].config == "" || filepath.Dir(d.pushes[0].config) != registry.settings.Runtime || d.pushes[0].context != defaultContext {
				t.Errorf("Push: got %+v, want one push with a directory of the runtime directory and the context %q", d.pushes, defaultContext)
			}
			requests, _ := r.seen()
			wantTail := []string{"GET /v2/app/manifests/" + tt.digest + " with", "HEAD /v2/app/manifests/1.0 with"}
			if len(requests) < 2 || !reflect.DeepEqual(requests[len(requests)-2:], wantTail) {
				t.Errorf("requests to the registry: got %q, want them to end with %q", requests, wantTail)
			}
			r.set(func(r *fakeRegistry) {
				if !strings.Contains(r.accept, mediaOCIIndex) || !strings.Contains(r.accept, mediaDockerImage) {
					t.Errorf("Accept: got %q, want the media types of indexes and manifests", r.accept)
				}
			})
			if d.count("RemoveContainer") != 0 {
				t.Error("RemoveContainer: got a call, want none after a push that was confirmed")
			}
		})
	}
}

// A push that cannot be confirmed fails and removes the container and the
// temporary Docker configuration directory: the registry does not hold
// the digest, the version tag names another digest or none, or the
// manifest names another configuration than the image that was built.
//
// Spec: IMG-026, IMG-037
func TestPush_NotConfirmed(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		prepare func(r *fakeRegistry)
	}{
		{name: "digest_not_held", prepare: func(r *fakeRegistry) {
			r.hold(pushedDigest, imageID, pushedDigest)
			delete(r.manifests, "/v2/app/manifests/"+pushedDigest)
		}},
		{name: "tag_names_another_digest", prepare: func(r *fakeRegistry) { r.hold(pushedDigest, imageID, otherDigest) }},
		{name: "tag_not_held", prepare: func(r *fakeRegistry) {
			r.hold(pushedDigest, imageID, pushedDigest)
			delete(r.manifests, "/v2/app/manifests/1.0")
		}},
		{name: "another_configuration", prepare: func(r *fakeRegistry) { r.hold(pushedDigest, otherDigest, pushedDigest) }},
		{name: "manifest_that_is_not_json", prepare: func(r *fakeRegistry) {
			r.hold(pushedDigest, imageID, pushedDigest)
			r.manifests["/v2/app/manifests/"+pushedDigest] = manifest{status: http.StatusOK, body: "not json"}
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			d, r := newDocker(t), newRegistry(t)
			registry := start(t, d, r)
			r.set(func(r *fakeRegistry) { tt.prepare(r) })
			got, err := registry.Push(t.Context(), imageID, "app", "1.0")
			if got != (Pushed{}) {
				t.Errorf("Push: got %+v, want nothing", got)
			}
			if failure := wantError(t, "Push", err); !strings.HasPrefix(failure.Step, "confirm the push of ") {
				t.Errorf("Push: got the step %q, want the confirmation", failure.Step)
			}
			if d.count("RemoveContainer") != 1 {
				t.Errorf("RemoveContainer: got %d calls, want 1", d.count("RemoveContainer"))
			}
			wantEmpty(t, registry.settings.Runtime)
		})
	}
}

// A step of Push that fails removes the container and the temporary
// Docker configuration directory, and the error is an *Error. A push that
// fails still removes its tag from the local image store.
//
// Spec: IMG-037
func TestPush_Failures(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		failOn string
		step   string
		calls  []string
	}{
		{name: "context", failOn: "CurrentContext", step: "prepare the Docker configuration of the push", calls: []string{"CurrentContext"}},
		{name: "tag", failOn: "TagImage", step: "tag the image " + imageID, calls: []string{"CurrentContext", "TagImage"}},
		{name: "push", failOn: "Push", step: "push ", calls: []string{"CurrentContext", "TagImage", "Push", "Untag"}},
		{name: "untag", failOn: "Untag", step: "remove the tag ", calls: []string{"CurrentContext", "TagImage", "Push", "Untag"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			d, r := newDocker(t), newRegistry(t)
			r.holds(pushedDigest, imageID, pushedDigest)
			registry := start(t, d, r)
			d.calls = nil
			d.failOn = tt.failOn
			_, err := registry.Push(t.Context(), imageID, "app", "1.0")
			failure := wantError(t, "Push", err)
			if !strings.HasPrefix(failure.Step, tt.step) || !errors.Is(err, errInjected) {
				t.Errorf("Push: got the step %q and the error %v, want the step %q and the injected error", failure.Step, err, tt.step)
			}
			var methods []string
			for _, c := range d.calls {
				method, _, _ := strings.Cut(c, " ")
				methods = append(methods, method)
			}
			want := append(append([]string(nil), tt.calls...), "RemoveContainer")
			if !reflect.DeepEqual(methods, want) {
				t.Errorf("calls: got %q, want %q", methods, want)
			}
			wantEmpty(t, registry.settings.Runtime)
		})
	}
}

// wantEmpty fails the test unless a directory holds nothing.
func wantEmpty(t *testing.T, directory string) {
	t.Helper()
	entries, err := os.ReadDir(directory)
	if err != nil {
		t.Fatalf("read %s: got error %v, want none", directory, err)
	}
	if len(entries) != 0 {
		names := make([]string, 0, len(entries))
		for _, entry := range entries {
			names = append(names, entry.Name())
		}
		t.Errorf("runtime directory: got %q, want it empty", names)
	}
}

// The temporary Docker configuration directory of the push lies in the
// runtime directory with the mode 0700. Its config.json has the mode 0600
// and holds the credential for the address of the local registry alone.
// It links to the contexts of the operator only where the operator has
// selected a context other than the default one, and the push uses that
// context. Close removes the directory.
//
// Spec: IMG-033
func TestPush_DockerConfiguration(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		current  string
		contexts string
		link     bool
	}{
		{name: "default_context", current: "default", contexts: "/home/operator/.docker/contexts", link: false},
		{name: "selected_context", current: "desktop", contexts: "/home/operator/.docker/contexts", link: true},
		{name: "selected_context_without_a_home", current: "desktop", contexts: "", link: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			d, r := newDocker(t), newRegistry(t)
			d.current, d.contexts = tt.current, tt.contexts
			r.holds(pushedDigest, imageID, pushedDigest)
			registry := start(t, d, r)
			if _, err := registry.Push(t.Context(), imageID, "app", "1.0"); err != nil {
				t.Fatalf("Push: got error %v, want none", err)
			}
			if len(d.pushes) != 1 {
				t.Fatalf("pushes: got %d, want 1", len(d.pushes))
			}
			config := d.pushes[0].config
			if d.pushes[0].context != tt.current {
				t.Errorf("Push: got the context %q, want %q", d.pushes[0].context, tt.current)
			}
			runtime := registry.settings.Runtime
			if filepath.Dir(config) != runtime || !strings.HasPrefix(filepath.Base(config), "docker-") {
				t.Errorf("configuration directory: got %s, want a folder docker-... of %s", config, runtime)
			}
			info, err := os.Lstat(config)
			if err != nil || !info.IsDir() || info.Mode().Perm() != 0o700 {
				t.Fatalf("configuration directory: got %v and error %v, want a directory with the mode 0700", info, err)
			}
			file := filepath.Join(config, "config.json")
			info, err = os.Lstat(file)
			if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 {
				t.Fatalf("config.json: got %v and error %v, want a regular file with the mode 0600", info, err)
			}
			data, err := os.ReadFile(file) //nolint:gosec // The file lies in a temporary directory of the test.
			if err != nil {
				t.Fatalf("read config.json: got error %v, want none", err)
			}
			var document map[string]map[string]map[string]string
			if err := json.Unmarshal(data, &document); err != nil {
				t.Fatalf("config.json: got a document that is not the expected JSON (error %v), want auths alone", err)
			}
			address := "127.0.0.1:" + strconv.Itoa(r.port)
			auth, held := document["auths"][address]["auth"]
			if len(document) != 1 || len(document["auths"]) != 1 || len(document["auths"][address]) != 1 || !held {
				t.Fatalf("config.json: got the members %d, %d, want auths with the one address %s and its auth alone", len(document), len(document["auths"]), address)
			}
			_, credential := registry.Credentials()
			if auth != base64.StdEncoding.EncodeToString(append([]byte("starshift:"), credential.Reveal()...)) {
				t.Error("config.json: got another auth, want the base-64 form of starshift:<credential>")
			}

			entries, err := os.ReadDir(config)
			if err != nil {
				t.Fatalf("read the configuration directory: got error %v, want none", err)
			}
			wantEntries := []string{"config.json"}
			if tt.link {
				wantEntries = append(wantEntries, "contexts")
			}
			var names []string
			for _, entry := range entries {
				names = append(names, entry.Name())
			}
			if !reflect.DeepEqual(names, wantEntries) {
				t.Errorf("configuration directory: got %q, want %q", names, wantEntries)
			}
			if tt.link {
				target, err := os.Readlink(filepath.Join(config, "contexts"))
				if err != nil || target != tt.contexts {
					t.Errorf("contexts: got the link to %q and error %v, want a link to %q", target, err, tt.contexts)
				}
			}

			// A second push uses the same directory.
			r.set(func(r *fakeRegistry) {
				r.manifests["/v2/app/manifests/2.0"] = manifest{status: http.StatusOK, digest: pushedDigest}
			})
			if _, err := registry.Push(t.Context(), imageID, "app", "2.0"); err != nil {
				t.Fatalf("second Push: got error %v, want none", err)
			}
			if len(d.pushes) != 2 || d.pushes[1].config != config || d.count("CurrentContext") != 1 {
				t.Errorf("second Push: got %+v and %d queries of the context, want the same directory and one query", d.pushes, d.count("CurrentContext"))
			}

			if err := registry.Close(t.Context()); err != nil {
				t.Fatalf("Close: got error %v, want none", err)
			}
			if _, err := os.Lstat(config); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("configuration directory after Close: got error %v, want that it does not exist", err)
			}
			wantEmpty(t, runtime)
		})
	}
}

// Close removes the container and the temporary Docker configuration
// directory, also after ctx has ended. A second call does nothing. A
// removal that fails is reported and tried again by the next call. A
// registry that was closed accepts no push and cannot be sealed.
//
// Spec: IMG-037
func TestClose(t *testing.T) {
	t.Parallel()
	t.Run("idempotent", func(t *testing.T) {
		t.Parallel()
		d, r := newDocker(t), newRegistry(t)
		r.holds(pushedDigest, imageID, pushedDigest)
		registry := start(t, d, r)
		if _, err := registry.Push(t.Context(), imageID, "app", "1.0"); err != nil {
			t.Fatalf("Push: got error %v, want none", err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if err := registry.Close(ctx); err != nil {
			t.Fatalf("Close: got error %v, want none", err)
		}
		if err := registry.Close(ctx); err != nil {
			t.Fatalf("second Close: got error %v, want none", err)
		}
		if got, want := d.count("RemoveContainer"), 1; got != want {
			t.Errorf("RemoveContainer: got %d calls, want %d", got, want)
		}
		if !reflect.DeepEqual(d.removal, []error{nil}) {
			t.Errorf("RemoveContainer: got the context errors %v, want a context that has not ended", d.removal)
		}
		if got, want := d.calls[len(d.calls)-1], "RemoveContainer starshift-transfer-"+testOperation; got != want {
			t.Errorf("last call: got %q, want %q", got, want)
		}
		wantEmpty(t, registry.settings.Runtime)

		d.calls = nil
		_, err := registry.Push(t.Context(), imageID, "app", "1.0")
		_ = wantError(t, "Push after Close", err)
		_ = wantError(t, "Seal after Close", registry.Seal(t.Context()))
		if len(d.calls) != 0 {
			t.Errorf("calls after Close: got %q, want none", d.calls)
		}
	})
	t.Run("removal_that_fails", func(t *testing.T) {
		t.Parallel()
		d, r := newDocker(t), newRegistry(t)
		registry := start(t, d, r)
		d.failOn = "RemoveContainer"
		if err := registry.Close(t.Context()); !errors.Is(err, errInjected) {
			t.Errorf("Close: got %v, want the error of the removal", err)
		}
		d.failOn = ""
		if err := registry.Close(t.Context()); err != nil {
			t.Errorf("second Close: got error %v, want none", err)
		}
		if err := registry.Close(t.Context()); err != nil {
			t.Errorf("third Close: got error %v, want none", err)
		}
		if got := d.count("RemoveContainer"); got != 2 {
			t.Errorf("RemoveContainer: got %d calls, want 2", got)
		}
	})
}

// Seal copies the configuration of the read-only mode into the container,
// restarts it, waits until the registry is ready again and checks that it
// refuses an upload with 405. Afterwards Push fails without a call of the
// docker program.
//
// Spec: IMG-033
func TestSeal(t *testing.T) {
	t.Parallel()
	d, r := newDocker(t), newRegistry(t)
	registry := start(t, d, r)
	d.calls = nil
	if err := registry.Seal(t.Context()); err != nil {
		t.Fatalf("Seal: got error %v, want none", err)
	}
	name := "starshift-transfer-" + testOperation
	if want := []string{"CopyInto " + name + " /etc/distribution", "RestartContainer " + name}; !reflect.DeepEqual(d.calls, want) {
		t.Errorf("calls:\n got %q\nwant %q", d.calls, want)
	}
	if len(d.copies) != 2 {
		t.Fatalf("copies: got %d, want 2", len(d.copies))
	}
	archive := d.copies[1]
	if want := []string{"config.yml"}; !reflect.DeepEqual(archive.names, want) {
		t.Fatalf("files of the archive: got %q, want %q", archive.names, want)
	}
	file := archive.files["config.yml"]
	if file.mode != 0o600 || !strings.Contains(file.content, "readonly:\n      enabled: true\n") {
		t.Errorf("config.yml: got the mode %o and %q, want the mode 600 and the read-only mode", file.mode, file.content)
	}
	if first := d.copies[0].files["config.yml"].content; strings.Replace(first, "enabled: false\nhttp:", "enabled: true\nhttp:", 1) != file.content {
		t.Errorf("config.yml: got %q, want the first configuration with the read-only mode alone changed", file.content)
	}
	requests, _ := r.seen()
	wantTail := []string{"GET /v2/ without", "GET /v2/ with", "POST /v2/starshift-probe/blobs/uploads/ with"}
	if len(requests) < 3 || !reflect.DeepEqual(requests[len(requests)-3:], wantTail) {
		t.Errorf("requests to the registry: got %q, want them to end with %q", requests, wantTail)
	}

	d.calls = nil
	_, err := registry.Push(t.Context(), imageID, "app", "1.0")
	_ = wantError(t, "Push after Seal", err)
	if len(d.calls) != 0 {
		t.Errorf("calls of Push after Seal: got %q, want none", d.calls)
	}
	if err := registry.Close(t.Context()); err != nil {
		t.Errorf("Close: got error %v, want none", err)
	}
}

// A registry that accepts an upload after the restart, or a step of Seal
// that fails, makes Seal fail and remove the container.
//
// Spec: IMG-033, IMG-037
func TestSeal_Failures(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		failOn string
		probe  int
		step   string
	}{
		{name: "upload_accepted", probe: http.StatusAccepted, step: "check the read-only mode"},
		{name: "upload_refused_otherwise", probe: http.StatusForbidden, step: "check the read-only mode"},
		{name: "copy", failOn: "CopyInto", step: "copy the configuration of the read-only mode into the container"},
		{name: "restart", failOn: "RestartContainer", step: "restart the container"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			d, r := newDocker(t), newRegistry(t)
			registry := start(t, d, r)
			d.failOn = tt.failOn
			r.set(func(r *fakeRegistry) { r.probe = tt.probe })
			failure := wantError(t, "Seal", registry.Seal(t.Context()))
			if failure.Step != tt.step {
				t.Errorf("Seal: got the step %q, want %q", failure.Step, tt.step)
			}
			if d.count("RemoveContainer") != 1 {
				t.Errorf("RemoveContainer: got %d calls, want 1", d.count("RemoveContainer"))
			}
			if tt.failOn != "" && !errors.Is(failure, errInjected) {
				t.Errorf("Seal: got %v, want the injected error", failure)
			}
		})
	}
}

// The runtime directory holds the marker of the operation from before the
// creation of the container until the container was removed, so that the
// runtime directory of an invocation that was killed names the local
// registry that it left. A marker that cannot be written creates no
// container.
//
// Spec: IMG-037
func TestMarker(t *testing.T) {
	t.Parallel()
	marker := "transfer-" + testOperation
	t.Run("lifetime", func(t *testing.T) {
		t.Parallel()
		d, r := newDocker(t), newRegistry(t)
		settings := settingsOf(t, r)
		d.runtime = settings.Runtime
		registry, err := Start(t.Context(), d, settings)
		if err != nil {
			t.Fatalf("Start: got error %v, want none", err)
		}
		if !d.marked {
			t.Errorf("marker when the container was created: got none, want %s", marker)
		}
		info, err := os.Stat(filepath.Join(settings.Runtime, marker))
		if err != nil || info.Mode().Perm() != 0o600 || info.Size() != 0 {
			t.Errorf("marker while the registry runs: got %v and %v, want an empty file with the mode 0600", info, err)
		}
		d.failOn = "RemoveContainer"
		if err := registry.Close(t.Context()); !errors.Is(err, errInjected) {
			t.Fatalf("Close: got %v, want the error of the removal", err)
		}
		if _, err := os.Stat(filepath.Join(settings.Runtime, marker)); err != nil {
			t.Errorf("marker after a removal that failed: got %v, want the marker", err)
		}
		d.failOn = ""
		if err := registry.Close(t.Context()); err != nil {
			t.Fatalf("second Close: got error %v, want none", err)
		}
		wantEmpty(t, settings.Runtime)
	})
	t.Run("marker_that_cannot_be_written", func(t *testing.T) {
		t.Parallel()
		d, r := newDocker(t), newRegistry(t)
		settings := settingsOf(t, r)
		settings.Runtime = filepath.Join(settings.Runtime, "missing")
		_, err := Start(t.Context(), d, settings)
		_ = wantError(t, "Start", err)
		if got := d.count("CreateRegistry"); got != 0 {
			t.Errorf("CreateRegistry: got %d calls, want none", got)
		}
	})
}

// The push records its tag with the image in the marker before it tags
// the image, so that the runtime directory of an invocation that is
// killed between the tag and its removal names the tag (IMG-037).
//
// Spec: IMG-037
func TestMarker_Tag(t *testing.T) {
	t.Parallel()
	d, r := newDocker(t), newRegistry(t)
	d.digest = imageID
	r.holds(imageID, otherDigest, imageID)
	settings := settingsOf(t, r)
	d.runtime = settings.Runtime
	registry, err := Start(t.Context(), d, settings)
	if err != nil {
		t.Fatalf("Start: got error %v, want none", err)
	}
	if _, err := registry.Push(t.Context(), imageID, "app", "1.0"); err != nil {
		t.Fatalf("Push: got error %v, want none", err)
	}
	want := imageID + " 127.0.0.1:" + strconv.Itoa(r.port) + "/app:1.0\n"
	if d.recorded != want {
		t.Errorf("marker when the image was tagged: got %q, want %q", d.recorded, want)
	}
	leftovers, err := ReadLeftovers([]string{"transfer-" + testOperation}, func(name string, _ int64) ([]byte, error) {
		return os.ReadFile(filepath.Join(settings.Runtime, name)) //nolint:gosec // A file of the runtime directory of the test.
	})
	wantLeft := []Leftover{{Operation: testOperation, Tags: []Tagged{{ImageID: imageID, Tag: "127.0.0.1:" + strconv.Itoa(r.port) + "/app:1.0"}}}}
	if err != nil || !reflect.DeepEqual(leftovers, wantLeft) {
		t.Errorf("ReadLeftovers of the marker: got %+v and %v, want %+v", leftovers, err, wantLeft)
	}
	if err := registry.Close(t.Context()); err != nil {
		t.Fatalf("Close: got error %v, want none", err)
	}
	wantEmpty(t, settings.Runtime)
}

// ReadLeftovers reads the tags that a marker records and leaves out every
// line that is no such record.
//
// Spec: IMG-037
func TestReadLeftovers(t *testing.T) {
	t.Parallel()
	other := strings.Repeat("f", 32)
	markers := map[string]string{
		"transfer-" + testOperation: imageID + " 127.0.0.1:15050/app:1.0\n" +
			"garbage\n" + pushedDigest + " registry.example.com/app:1.0\n" + "sha256:abc 127.0.0.1:15050/app:2.0\n" +
			otherDigest + " 127.0.0.1:99999/app:3.0\n" + otherDigest + " 127.0.0.1:15051/shop/app:4.0",
		"transfer-" + other: "",
	}
	read := func(name string, _ int64) ([]byte, error) { return []byte(markers[name]), nil }
	got, err := ReadLeftovers([]string{"ssh_config", "transfer-" + other, "transfer-" + testOperation}, read)
	want := []Leftover{
		{Operation: testOperation, Tags: []Tagged{{ImageID: imageID, Tag: "127.0.0.1:15050/app:1.0"}, {ImageID: otherDigest, Tag: "127.0.0.1:15051/shop/app:4.0"}}},
		{Operation: other},
	}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("ReadLeftovers:\n got %+v and %v\nwant %+v", got, err, want)
	}
	if _, err := ReadLeftovers([]string{"transfer-" + testOperation}, func(string, int64) ([]byte, error) { return nil, errInjected }); !errors.Is(err, errInjected) {
		t.Errorf("ReadLeftovers with a marker that cannot be read: got %v, want the error of the read", err)
	}
}

// fakeCleaner stands in for the docker program in the removal of a
// leftover local registry: it holds the images by their tags.
type fakeCleaner struct {
	images map[string]localdocker.Image
	// failOn names the method whose calls fail with errInjected.
	failOn string
	calls  []string
}

func (c *fakeCleaner) RemoveContainer(_ context.Context, container string) error {
	c.calls = append(c.calls, "RemoveContainer "+container)
	if c.failOn == "RemoveContainer" {
		return errInjected
	}
	return nil
}

func (c *fakeCleaner) InspectImage(_ context.Context, reference string) (localdocker.Image, error) {
	c.calls = append(c.calls, "InspectImage "+reference)
	if c.failOn == "InspectImage" {
		return localdocker.Image{}, errInjected
	}
	image, found := c.images[reference]
	if !found {
		return localdocker.Image{}, localdocker.ErrNoSuchImage
	}
	return image, nil
}

func (c *fakeCleaner) Untag(_ context.Context, tag string) error {
	c.calls = append(c.calls, "Untag "+tag)
	return nil
}

// freePort returns a port on 127.0.0.1 that was free a moment ago.
func freePort(t *testing.T) int {
	t.Helper()
	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("find a free port: %v", err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	if err := listener.Close(); err != nil {
		t.Fatalf("close the listener: %v", err)
	}
	return port
}

// Clean removes the container of a leftover local registry and then each
// tag of its push that still names the recorded image while its port is
// free. A tag that names another image or none is left, a tag that is the
// last name of its image stays, and a port in use or a failure keeps the
// leftover for a later invocation.
//
// Spec: IMG-037, IMG-023
func TestClean(t *testing.T) {
	t.Parallel()
	port := freePort(t)
	tagOf := func(version string) string { return "127.0.0.1:" + strconv.Itoa(port) + "/app:" + version }
	named := localdocker.Image{ID: imageID, Tags: []string{"app:1.0", tagOf("1.0")}}
	images := map[string]localdocker.Image{
		tagOf("1.0"): named,
		tagOf("2.0"): {ID: otherDigest, Tags: []string{"app:2.0", tagOf("2.0")}},
		tagOf("3.0"): {ID: imageID, Tags: []string{tagOf("3.0")}},
	}
	left := Leftover{Operation: testOperation, Tags: []Tagged{
		{ImageID: imageID, Tag: tagOf("1.0")},
		{ImageID: imageID, Tag: tagOf("2.0")},
		{ImageID: imageID, Tag: tagOf("3.0")},
		{ImageID: imageID, Tag: tagOf("4.0")},
	}}
	t.Run("tags", func(t *testing.T) {
		t.Parallel()
		c := &fakeCleaner{images: images}
		got, err := Clean(t.Context(), c, left)
		want := Cleaned{Container: Name(testOperation), Untagged: []string{tagOf("1.0")}, Kept: []string{tagOf("3.0")}}
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("Clean: got %+v and %v, want %+v", got, err, want)
		}
		if c.calls[0] != "RemoveContainer "+Name(testOperation) {
			t.Errorf("calls: got %q, want the container removed first", c.calls)
		}
	})
	t.Run("port_in_use", func(t *testing.T) {
		listener, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("listen: %v", err)
		}
		defer func() { _ = listener.Close() }()
		held := "127.0.0.1:" + strconv.Itoa(listener.Addr().(*net.TCPAddr).Port) + "/app:1.0"
		c := &fakeCleaner{images: map[string]localdocker.Image{held: named}}
		_, err = Clean(t.Context(), c, Leftover{Operation: testOperation, Tags: []Tagged{{ImageID: imageID, Tag: held}}})
		if !errors.Is(err, ErrPortHeld) {
			t.Errorf("Clean while the port is in use: got %v, want ErrPortHeld", err)
		}
		for _, call := range c.calls {
			if strings.HasPrefix(call, "Untag") {
				t.Errorf("calls: got %q, want no tag removed", c.calls)
			}
		}
	})
	for _, method := range []string{"RemoveContainer", "InspectImage"} {
		t.Run(method+"_fails", func(t *testing.T) {
			t.Parallel()
			c := &fakeCleaner{images: images, failOn: method}
			if _, err := Clean(t.Context(), c, left); !errors.Is(err, errInjected) {
				t.Errorf("Clean: got %v, want the error of %s", err, method)
			}
			for _, call := range c.calls {
				if strings.HasPrefix(call, "Untag") {
					t.Errorf("calls: got %q, want no tag removed", c.calls)
				}
			}
		})
	}
}

// Leftovers reads the operations of the markers among the entries of a
// runtime directory, and nothing else.
//
// Spec: IMG-037
func TestLeftovers(t *testing.T) {
	t.Parallel()
	other := strings.Repeat("f", 32)
	entries := []string{"ssh_config", "transfer-" + other, "docker-abc", "transfer-" + testOperation, "transfer-", "transfer-ABCDEF", "transfer-" + testOperation + "0", "c0"}
	if got, want := Leftovers(entries), []string{testOperation, other}; !reflect.DeepEqual(got, want) {
		t.Errorf("Leftovers: got %q, want %q", got, want)
	}
	if got := Leftovers(nil); len(got) != 0 {
		t.Errorf("Leftovers without entries: got %q, want none", got)
	}
}

// The names and references of the local registry.
func TestNames(t *testing.T) {
	t.Parallel()
	tests := []struct {
		got, want string
	}{
		{Name("abc"), "starshift-transfer-abc"},
		{Registry(15050), "127.0.0.1:15050"},
		{Reference(15050, "app", pushedDigest), "127.0.0.1:15050/app@" + pushedDigest},
		{(&Error{Step: "start the container", Err: errInjected}).Error(), "the local registry: start the container: injected failure"},
	}
	for _, tt := range tests {
		if tt.got != tt.want {
			t.Errorf("got %q, want %q", tt.got, tt.want)
		}
	}
}
