// Package transfer runs the local registry of a deployment without a
// registry (docs/spec/03-build-and-images.md, IMG-032 to IMG-034,
// IMG-037): one container of the official registry image in the Docker
// Engine of the operator machine, published on 127.0.0.1 alone, which
// answers only requests with the random credential of the invocation.
//
// The credential reaches the registry as a bcrypt entry of the file of
// its htpasswd access controller (F-1100), and the Docker program of the
// operator machine through a temporary Docker configuration directory in
// the runtime directory of the invocation
// (docs/spec/16-security.md, SEC-026). Both the configuration file of
// the registry and that entry are copied into the container as a tar
// stream on the standard input of the docker program: no file of the
// operator machine holds them. The registry sets no option through its
// environment (F-608, F-610).
//
// The package is the one place of the product that opens network
// connections itself (SEC-020): the requests of the checks below go to
// the registry on 127.0.0.1 of the operator machine, through no proxy.
//
//   - Before the first push, the registry answers a request without the
//     credential with 401 and one with the credential with 200.
//   - After the last push it is restarted in read-only mode (F-607), and
//     an upload with the credential is answered with 405 before the
//     registry is reported ready for the servers.
//   - After each push the registry holds the reported digest, the version
//     tag names it, and it is the image that was pushed (IMG-026).
//
// A check that fails removes the container: the registry then serves
// nothing.
package transfer

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/brmnl/starshift/internal/localdocker"
	"github.com/brmnl/starshift/internal/secret"
	"github.com/brmnl/starshift/internal/state"
)

const (
	// DefaultPort is the default of registry.transfer.port.
	DefaultPort = 15050
	// Address is the address of the local registry on the operator machine
	// and of the forwarding on a server (IMG-033).
	Address = "127.0.0.1"
	// containerPrefix begins the name of the container,
	// starshift-transfer-<operation>.
	containerPrefix = "starshift-transfer-"
	// markerPrefix begins the name of the marker of the runtime
	// directory, transfer-<operation>.
	markerPrefix = "transfer-"
	// containerPort is the port on which the registry listens in its
	// container.
	containerPort = 5000
	// configDir is the directory of the configuration file in the image
	// (F-606), and configName and passwordName the names of the
	// configuration file and of the htpasswd file in it.
	configDir    = "/etc/distribution"
	configName   = "config.yml"
	passwordName = "htpasswd"
	// username is the user name of the credential. Only the password is
	// secret.
	username = "starshift"
	// credentialBytes is the number of random bytes of the credential.
	credentialBytes = 32
	// readyLimit is the time that the registry has to answer after its
	// start (IMG-033), and pollInterval the time between two checks.
	readyLimit   = 30 * time.Second
	pollInterval = 100 * time.Millisecond
	// requestLimit is the deadline of one request to the registry.
	requestLimit = 10 * time.Second
	// removeLimit is the deadline of the removal of the container, which
	// runs also after the work of the invocation ended.
	removeLimit = 30 * time.Second
	// answerLimit is the number of bytes of an answer that are read.
	answerLimit = 4 << 20
	// probeRepository is the repository of the upload with which the
	// read-only mode is checked. The upload is refused and creates
	// nothing.
	probeRepository = "starshift-probe"
	// realm is the realm of the challenge of the registry.
	realm = "starshift"
	// defaultContext is the name of the context of Docker that the
	// operator has not chosen.
	defaultContext = "default"
	// markerLimit is the number of bytes of a marker that are read.
	markerLimit = 64 << 10
)

// Name returns the name of the container of the local registry of an
// operation.
func Name(operation string) string {
	return containerPrefix + operation
}

// Leftovers returns the operations whose local registry the entries of a
// runtime directory name by their markers (IMG-037). An invocation writes
// the marker of its operation into its runtime directory before it
// creates the container and removes it after the container was removed,
// so the runtime directory of an invocation that was killed, or that
// ended at once, names every local registry that it may have left.
func Leftovers(entries []string) []string {
	var operations []string
	for _, entry := range entries {
		if operation, marked := markerOf(entry); marked {
			operations = append(operations, operation)
		}
	}
	slices.Sort(operations)
	return operations
}

// IsMarker reports whether the name of an entry of a runtime directory is
// the marker of a local registry. An invocation that ends at once keeps
// its markers (IMG-037).
func IsMarker(name string) bool {
	_, marked := markerOf(name)
	return marked
}

// markerOf returns the operation of a marker by its name, and false for
// a name that is no marker.
func markerOf(name string) (string, bool) {
	operation, marked := strings.CutPrefix(name, markerPrefix)
	return operation, marked && state.ValidOperation(operation)
}

// Tagged is a tag that the push of a local registry gives an image of the
// local image store: 127.0.0.1:<port>/<image>:<version> (IMG-033).
type Tagged struct {
	// ImageID is the image ID of the image that was given the tag.
	ImageID string
	// Tag is the tag.
	Tag string
}

// port returns the port of the local registry that the tag names.
func (t Tagged) port() (int, bool) {
	rest, found := strings.CutPrefix(t.Tag, Address+":")
	if !found {
		return 0, false
	}
	text, _, found := strings.Cut(rest, "/")
	if !found {
		return 0, false
	}
	port, err := strconv.Atoi(text)
	return port, err == nil && port > 0 && port <= 65535
}

// Leftover is a local registry that a killed invocation may have left, as
// the marker of its runtime directory names it, with the tags that its
// push gave images of the local image store.
type Leftover struct {
	Operation string
	Tags      []Tagged
}

// ReadLeftovers returns the local registries that the markers among the
// entries of a stale runtime directory name, each with the tags of its
// push that the marker records. read returns at most limit bytes of the
// content of an entry. A line that is not a record of a tag of the local
// registry is left out.
func ReadLeftovers(entries []string, read func(name string, limit int64) ([]byte, error)) ([]Leftover, error) {
	var leftovers []Leftover
	for _, operation := range Leftovers(entries) {
		content, err := read(markerPrefix+operation, markerLimit)
		if err != nil {
			return nil, err
		}
		left := Leftover{Operation: operation}
		for line := range strings.Lines(string(content)) {
			fields := strings.Fields(line)
			if len(fields) != 2 || !digestPattern.MatchString(fields[0]) {
				continue
			}
			tagged := Tagged{ImageID: fields[0], Tag: fields[1]}
			if _, valid := tagged.port(); valid {
				left.Tags = append(left.Tags, tagged)
			}
		}
		leftovers = append(leftovers, left)
	}
	return leftovers, nil
}

// digestPattern matches an image ID: a digest of SHA-256.
var digestPattern = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

// Cleaner is the docker program of the operator machine as the removal
// of a leftover local registry needs it. *localdocker.Client is one.
type Cleaner interface {
	RemoveContainer(ctx context.Context, container string) error
	InspectImage(ctx context.Context, reference string) (localdocker.Image, error)
	Untag(ctx context.Context, tag string) error
}

// Cleaned is what Clean did with a leftover local registry.
type Cleaned struct {
	// Container is the name of the container that was removed, or that
	// did not exist any more.
	Container string
	// Untagged holds the tags that were removed from the local image
	// store, and Kept those that stay because each is the last name of
	// its image.
	Untagged []string
	Kept     []string
}

// ErrPortHeld reports that the port of a tag of a leftover is in use: the
// tag may be that of the push of an invocation that runs, so it is not
// removed now.
var ErrPortHeld = errors.New("the port of the local registry is in use, so a tag of that name may belong to a push that runs")

// Clean removes the container of a local registry that a killed
// invocation left, with its storage, and then each tag of its push that
// the local image store still holds (IMG-037). A tag is removed only
// where it is known to be that of the push: the marker records it with
// the image before the tag is set, the tag still names that image, and no
// local registry holds the port of the tag, so no invocation that runs
// pushes under that name. A tag that names another image, or none, is
// left; a tag that is the last name of its image stays, because no image
// is removed from the local image store (IMG-023). An error means that
// something of the leftover may remain: the caller keeps the marker, and
// a later invocation calls Clean again.
func Clean(ctx context.Context, docker Cleaner, left Leftover) (Cleaned, error) {
	cleaned := Cleaned{Container: Name(left.Operation)}
	if err := docker.RemoveContainer(ctx, cleaned.Container); err != nil {
		return cleaned, fmt.Errorf("remove the local registry %s: %w", cleaned.Container, err)
	}
	for _, tagged := range left.Tags {
		image, err := docker.InspectImage(ctx, tagged.Tag)
		switch {
		case errors.Is(err, localdocker.ErrNoSuchImage):
			continue
		case err != nil:
			return cleaned, fmt.Errorf("inspect the tag %s: %w", tagged.Tag, err)
		case image.ID != tagged.ImageID:
			continue
		case len(image.Tags) < 2:
			cleaned.Kept = append(cleaned.Kept, tagged.Tag)
			continue
		}
		if port, _ := tagged.port(); !PortFree(ctx, port) {
			return cleaned, fmt.Errorf("remove the tag %s: %w", tagged.Tag, ErrPortHeld)
		}
		if err := docker.Untag(ctx, tagged.Tag); err != nil {
			return cleaned, fmt.Errorf("remove the tag %s: %w", tagged.Tag, err)
		}
		cleaned.Untagged = append(cleaned.Untagged, tagged.Tag)
	}
	return cleaned, nil
}

// Registry returns the registry address of the local registry for a port,
// 127.0.0.1:<port>.
func Registry(port int) string {
	return Address + ":" + strconv.Itoa(port)
}

// Reference returns the reference under which a server pulls a delivered
// image: 127.0.0.1:<port>/<image>@<digest> (IMG-032).
func Reference(port int, image, digest string) string {
	return Registry(port) + "/" + image + "@" + digest
}

// PortFree reports whether a port on 127.0.0.1 of the operator machine is
// free: whether a listener can be opened on it (IMG-046). The listener is
// closed at once.
func PortFree(ctx context.Context, port int) bool {
	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp4", Registry(port))
	if err != nil {
		return false
	}
	return listener.Close() == nil
}

// Docker is the docker program of the operator machine, as the local
// registry needs it. *localdocker.Client is one.
type Docker interface {
	ProvideImage(ctx context.Context, reference string) error
	CreateRegistry(ctx context.Context, spec localdocker.RegistryContainer) error
	CopyInto(ctx context.Context, container, directory string, archive io.Reader) error
	StartContainer(ctx context.Context, container string) error
	RestartContainer(ctx context.Context, container string) error
	RemoveContainer(ctx context.Context, container string) error
	TagImage(ctx context.Context, image, tag string) error
	Untag(ctx context.Context, tag string) error
	Push(ctx context.Context, tag, config, context string) (string, error)
	CurrentContext(ctx context.Context) (string, error)
	Contexts() string
}

// Settings are what a local registry is started with.
type Settings struct {
	// Image is registry.transfer.image, a reference with a digest.
	Image string
	// Port is registry.transfer.port.
	Port int
	// Operation is the operation identifier of the invocation.
	Operation string
	// Runtime is the path of the runtime directory of the invocation, in
	// which the temporary Docker configuration directory of the push is
	// created.
	Runtime string
}

// Error reports a local registry that could not be started, pushed to or
// sealed. The container was removed.
type Error struct {
	// Step names what failed.
	Step string
	// Err is the cause.
	Err error
}

// Error states the step and the cause.
func (e *Error) Error() string {
	return "the local registry: " + e.Step + ": " + e.Err.Error()
}

// Unwrap returns the cause.
func (e *Error) Unwrap() error {
	return e.Err
}

// LocalRegistry is a running local registry. Its methods are used by one
// goroutine.
type LocalRegistry struct {
	docker   Docker
	settings Settings
	name     string
	// credential is the password of the invocation.
	credential secret.Value
	// config is the path of the temporary Docker configuration directory,
	// and folder its name in the runtime directory; both empty until the
	// first push.
	config string
	folder string
	// context is the context of Docker of the operator, which the push
	// uses.
	context string
	client  *http.Client
	// sealed states that the registry runs in read-only mode.
	sealed bool
	// removed states that the container was removed, and marked that the
	// marker of the operation lies in the runtime directory.
	removed bool
	marked  bool
}

// Start creates the credential of the invocation, starts the local
// registry with it and waits until it is ready: it refuses a request
// without the credential and answers one with it. The image of the
// registry is pulled when the operator machine does not hold it. On
// failure nothing remains: the container is removed, and the error is an
// *Error.
func Start(ctx context.Context, docker Docker, settings Settings) (*LocalRegistry, error) {
	credential, err := newCredential()
	if err != nil {
		return nil, &Error{Step: "create the credential", Err: err}
	}
	entry, err := passwordEntry(credential)
	if err != nil {
		return nil, &Error{Step: "create the credential", Err: err}
	}
	r := &LocalRegistry{
		docker:     docker,
		settings:   settings,
		name:       Name(settings.Operation),
		credential: credential,
		client:     newClient(),
	}
	fail := func(step string, err error) (*LocalRegistry, error) {
		return nil, errors.Join(&Error{Step: step, Err: err}, r.Close(ctx))
	}
	if err := docker.ProvideImage(ctx, settings.Image); err != nil {
		return nil, &Error{Step: "provide the image " + settings.Image, Err: err}
	}
	// The marker comes before the container, so that a later invocation
	// finds every container that this one may leave (IMG-037).
	if err := r.mark(); err != nil {
		return nil, &Error{Step: "mark the runtime directory", Err: err}
	}
	if err := docker.CreateRegistry(ctx, localdocker.RegistryContainer{
		Name:          r.name,
		Image:         settings.Image,
		Operation:     settings.Operation,
		Port:          settings.Port,
		ContainerPort: containerPort,
	}); err != nil {
		return fail("create the container "+r.name, err)
	}
	archive, err := files(map[string][]byte{configName: configuration(false), passwordName: entry})
	if err != nil {
		return fail("prepare the configuration", err)
	}
	if err := docker.CopyInto(ctx, r.name, configDir, bytes.NewReader(archive)); err != nil {
		return fail("copy the configuration into the container", err)
	}
	if err := docker.StartContainer(ctx, r.name); err != nil {
		return fail("start the container", err)
	}
	if err := r.await(ctx); err != nil {
		return fail("wait for the registry", err)
	}
	return r, nil
}

// Registry returns the registry address of the local registry.
func (r *LocalRegistry) Registry() string {
	return Registry(r.settings.Port)
}

// Port returns the port of the local registry.
func (r *LocalRegistry) Port() int {
	return r.settings.Port
}

// Credentials returns the user name and the credential of the invocation,
// which every request to the registry carries.
func (r *LocalRegistry) Credentials() (string, secret.Value) {
	return username, r.credential
}

// Pushed is an image that the local registry holds.
type Pushed struct {
	// Digest is the release digest: the digest that the push reported and
	// that the checks confirmed (IMG-007, IMG-026).
	Digest string
	// Reference is the reference by which a server pulls it (IMG-032).
	Reference string
}

// Push pushes a built image by its image ID under <image>:<version> and
// confirms that the registry holds what was pushed (IMG-026). The tag
// 127.0.0.1:<port>/<image>:<version> that the push needs in the local
// image store is removed afterwards. A failure removes the container, and
// the error is an *Error.
func (r *LocalRegistry) Push(ctx context.Context, imageID, image, version string) (Pushed, error) {
	if r.sealed || r.removed {
		return Pushed{}, &Error{Step: "push " + image, Err: errors.New("the registry accepts no push any more")}
	}
	fail := func(step string, err error) (Pushed, error) {
		return Pushed{}, errors.Join(&Error{Step: step, Err: err}, r.Close(ctx))
	}
	if r.config == "" {
		if err := r.prepareConfig(ctx); err != nil {
			return fail("prepare the Docker configuration of the push", err)
		}
	}
	tag := r.Registry() + "/" + image + ":" + version
	// The marker records the tag before it is set, so that a later
	// invocation removes it where this one is killed before it removes
	// the tag itself (IMG-037).
	if err := r.note(Tagged{ImageID: imageID, Tag: tag}); err != nil {
		return fail("record the tag "+tag+" in the marker of the runtime directory", err)
	}
	if err := r.docker.TagImage(ctx, imageID, tag); err != nil {
		return fail("tag the image "+imageID, err)
	}
	digest, pushErr := r.docker.Push(ctx, tag, r.config, r.context)
	untagErr := r.docker.Untag(ctx, tag)
	if pushErr != nil {
		return fail("push "+tag+"; delivery without a registry needs a Docker Engine on the operator machine that reaches a port published on 127.0.0.1", pushErr)
	}
	if untagErr != nil {
		return fail("remove the tag "+tag+" from the local image store", untagErr)
	}
	if err := r.confirm(ctx, image, version, digest, imageID); err != nil {
		return fail("confirm the push of "+tag, err)
	}
	return Pushed{Digest: digest, Reference: Reference(r.settings.Port, image, digest)}, nil
}

// Seal switches the registry to read-only mode through its configuration
// file and a restart (IMG-033), waits until it is ready again and checks
// that it refuses an upload. Only then may a server reach it. A failure
// removes the container, and the error is an *Error.
func (r *LocalRegistry) Seal(ctx context.Context) error {
	if r.removed {
		return &Error{Step: "switch to read-only mode", Err: errors.New("the container was removed")}
	}
	fail := func(step string, err error) error {
		return errors.Join(&Error{Step: step, Err: err}, r.Close(ctx))
	}
	archive, err := files(map[string][]byte{configName: configuration(true)})
	if err != nil {
		return fail("prepare the configuration", err)
	}
	if err := r.docker.CopyInto(ctx, r.name, configDir, bytes.NewReader(archive)); err != nil {
		return fail("copy the configuration of the read-only mode into the container", err)
	}
	if err := r.docker.RestartContainer(ctx, r.name); err != nil {
		return fail("restart the container", err)
	}
	if err := r.await(ctx); err != nil {
		return fail("wait for the registry after its restart", err)
	}
	status, _, err := r.request(ctx, http.MethodPost, "/v2/"+probeRepository+"/blobs/uploads/", true, nil)
	switch {
	case err != nil:
		return fail("check the read-only mode", err)
	case status != http.StatusMethodNotAllowed:
		return fail("check the read-only mode", fmt.Errorf("an upload was answered with the status %d, not with 405", status))
	}
	r.sealed = true
	return nil
}

// Close removes the container of the local registry with its storage and
// the temporary Docker configuration directory. It runs also after ctx
// has ended, with a deadline of its own. A second call does nothing.
func (r *LocalRegistry) Close(ctx context.Context) error {
	var problems []error
	if !r.removed {
		limited, cancel := context.WithTimeout(context.WithoutCancel(ctx), removeLimit)
		defer cancel()
		if err := r.docker.RemoveContainer(limited, r.name); err != nil {
			problems = append(problems, fmt.Errorf("remove the container %s: %w", r.name, err))
		} else {
			r.removed = true
		}
	}
	if r.removed && r.marked {
		if err := removeFolder(r.settings.Runtime, markerPrefix+r.settings.Operation); err != nil {
			problems = append(problems, fmt.Errorf("remove the marker of the runtime directory: %w", err))
		} else {
			r.marked = false
		}
	}
	if r.folder != "" {
		if err := removeFolder(r.settings.Runtime, r.folder); err != nil {
			problems = append(problems, fmt.Errorf("remove the temporary Docker configuration directory: %w", err))
		} else {
			r.folder, r.config = "", ""
		}
	}
	r.client.CloseIdleConnections()
	return errors.Join(problems...)
}

// mark creates the marker of the operation in the runtime directory: an
// empty file with the mode 0600, created exclusively.
func (r *LocalRegistry) mark() error {
	if !state.ValidOperation(r.settings.Operation) {
		return fmt.Errorf("the operation identifier %q is not valid", r.settings.Operation)
	}
	root, err := os.OpenRoot(r.settings.Runtime)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }() // The file was closed before.
	file, err := root.OpenFile(markerPrefix+r.settings.Operation, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	r.marked = true
	return nil
}

// note appends the record of a tag to the marker of the operation: the
// image ID and the tag, on one line.
func (r *LocalRegistry) note(tagged Tagged) error {
	if !r.marked {
		return errors.New("the runtime directory holds no marker of the operation")
	}
	if !digestPattern.MatchString(tagged.ImageID) || strings.ContainsAny(tagged.Tag, " \t\n") {
		return fmt.Errorf("the image ID %q or the tag %q cannot be recorded", tagged.ImageID, tagged.Tag)
	}
	root, err := os.OpenRoot(r.settings.Runtime)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }() // The file was closed before.
	file, err := root.OpenFile(markerPrefix+r.settings.Operation, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		return err
	}
	_, err = file.WriteString(tagged.ImageID + " " + tagged.Tag + "\n")
	return errors.Join(err, file.Close())
}

// newCredential returns a new random credential: 32 bytes of the secure
// random source of the system in the URL-safe base-64 encoding.
func newCredential() (secret.Value, error) {
	random := make([]byte, credentialBytes)
	defer clear(random)
	if _, err := rand.Read(random); err != nil {
		return secret.Value{}, err
	}
	encoded := make([]byte, base64.RawURLEncoding.EncodedLen(len(random)))
	defer clear(encoded)
	base64.RawURLEncoding.Encode(encoded, random)
	return secret.New(encoded), nil
}

// passwordEntry returns the line of the htpasswd file: the user name and
// the bcrypt hash of the credential, with the lowest cost (F-1100). The
// credential has 256 bits of entropy, so a higher cost adds nothing to
// its strength and would slow the check of every request of a pull.
func passwordEntry(credential secret.Value) ([]byte, error) {
	hash, err := bcrypt.GenerateFromPassword(credential.Reveal(), bcrypt.MinCost)
	if err != nil {
		return nil, err
	}
	return append(append([]byte(username+":"), hash...), '\n'), nil
}

// configuration returns the configuration file of the registry: storage
// in its container, no deletion, the htpasswd access controller, the
// listener of the container, and read-only mode when readOnly is set
// (F-607). It names no debug listener and no redirect.
func configuration(readOnly bool) []byte {
	return []byte(`version: 0.1
log:
  level: warn
  accesslog:
    disabled: true
storage:
  filesystem:
    rootdirectory: /var/lib/registry
  delete:
    enabled: false
  maintenance:
    uploadpurging:
      enabled: false
    readonly:
      enabled: ` + strconv.FormatBool(readOnly) + `
http:
  addr: :` + strconv.Itoa(containerPort) + `
auth:
  htpasswd:
    realm: ` + realm + `
    path: ` + configDir + "/" + passwordName + `
`)
}

// files returns a tar archive of regular files with the mode 0600, in the
// order of their names.
func files(content map[string][]byte) ([]byte, error) {
	names := make([]string, 0, len(content))
	for name := range content {
		names = append(names, name)
	}
	slices.Sort(names)
	var buffer bytes.Buffer
	archive := tar.NewWriter(&buffer)
	for _, name := range names {
		if err := archive.WriteHeader(&tar.Header{Name: name, Mode: 0o600, Size: int64(len(content[name])), Typeflag: tar.TypeReg, Format: tar.FormatPAX}); err != nil {
			return nil, err
		}
		if _, err := archive.Write(content[name]); err != nil {
			return nil, err
		}
	}
	if err := archive.Close(); err != nil {
		return nil, err
	}
	return buffer.Bytes(), nil
}

// prepareConfig creates the temporary Docker configuration directory of
// the push in the runtime directory: mode 0700, a file config.json with
// the mode 0600 that holds the credential for the address of the local
// registry alone, and a link to the contexts of the operator, so that the
// push reaches the Docker Engine of the context that the operator
// selected (SCT-022, SEC-026).
func (r *LocalRegistry) prepareConfig(ctx context.Context) error {
	current, err := r.docker.CurrentContext(ctx)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(r.settings.Runtime)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }() // Every file was closed before.
	folder := "docker-" + strings.ToLower(rand.Text())
	if err := root.Mkdir(folder, 0o700); err != nil {
		return err
	}
	r.folder = folder
	if err := root.Chmod(folder, 0o700); err != nil {
		return err
	}
	document := dockerConfig(r.Registry(), r.credential)
	defer clear(document)
	file, err := root.OpenFile(folder+"/config.json", os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	err = file.Chmod(0o600)
	if err == nil {
		_, err = file.Write(document)
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	// The default context needs no file of the contexts of the operator:
	// it is the engine of DOCKER_HOST or of the default socket.
	if contexts := r.docker.Contexts(); current != defaultContext && contexts != "" {
		if err := root.Symlink(contexts, folder+"/contexts"); err != nil {
			return err
		}
	}
	r.config = filepath.Join(r.settings.Runtime, folder)
	r.context = current
	return nil
}

// dockerConfig returns the Docker configuration file with the credential
// of the invocation for one registry address. It is built from bytes, so
// that the credential passes through no formatting.
func dockerConfig(registry string, credential secret.Value) []byte {
	pair := append([]byte(username+":"), credential.Reveal()...)
	defer clear(pair)
	auth := make([]byte, base64.StdEncoding.EncodedLen(len(pair)))
	base64.StdEncoding.Encode(auth, pair)
	document := []byte(`{"auths":{"` + registry + `":{"auth":"`)
	document = append(document, auth...)
	clear(auth)
	return append(document, `"}}}`+"\n"...)
}

// removeFolder removes a folder of the runtime directory with its
// content, or a file of it. An entry that does not exist is no error.
func removeFolder(runtime, folder string) error {
	root, err := os.OpenRoot(runtime)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return errors.Join(root.RemoveAll(folder), root.Close())
}

// newClient returns the HTTP client of the checks: no proxy, no reuse of
// connections, and connections to 127.0.0.1 alone.
func newClient() *http.Client {
	dialer := &net.Dialer{Timeout: requestLimit}
	return &http.Client{
		Transport: &http.Transport{
			Proxy: nil,
			DialContext: func(ctx context.Context, _, address string) (net.Conn, error) {
				host, _, err := net.SplitHostPort(address)
				if err != nil || host != Address {
					return nil, fmt.Errorf("transfer: the address %s is not on %s", address, Address)
				}
				return dialer.DialContext(ctx, "tcp4", address)
			},
			DisableKeepAlives: true,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// request sends one request to the registry, with the credential where
// authorised is set, and returns the status, the headers and at most
// answerLimit bytes of the body.
func (r *LocalRegistry) request(ctx context.Context, method, target string, authorised bool, header map[string]string) (int, http.Header, error) {
	status, headers, _, err := r.exchange(ctx, method, target, authorised, header)
	return status, headers, err
}

// exchange is request with the body of the answer.
func (r *LocalRegistry) exchange(ctx context.Context, method, target string, authorised bool, header map[string]string) (int, http.Header, []byte, error) {
	limited, cancel := context.WithTimeout(ctx, requestLimit)
	defer cancel()
	request, err := http.NewRequestWithContext(limited, method, "http://"+r.Registry()+target, nil)
	if err != nil {
		return 0, nil, nil, err
	}
	for name, value := range header {
		request.Header.Set(name, value)
	}
	if authorised {
		pair := append([]byte(username+":"), r.credential.Reveal()...)
		request.Header.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString(pair))
		clear(pair)
	}
	response, err := r.client.Do(request)
	if err != nil {
		return 0, nil, nil, err
	}
	defer func() { _ = response.Body.Close() }() // The body was read; closing it adds nothing.
	body, err := io.ReadAll(io.LimitReader(response.Body, answerLimit))
	if err != nil {
		return 0, nil, nil, err
	}
	return response.StatusCode, response.Header, body, nil
}

// await waits until the registry answers /v2/ with 401 and a challenge
// of the htpasswd access controller without the credential, and with 200
// with it, within readyLimit. A registry that answers without the
// credential is an error at once.
func (r *LocalRegistry) await(ctx context.Context) error {
	limited, cancel := context.WithTimeout(ctx, readyLimit)
	defer cancel()
	var last error
	for {
		status, header, err := r.request(limited, http.MethodGet, "/v2/", false, nil)
		switch {
		case err != nil:
			last = err
		case status == http.StatusOK:
			return errors.New("the registry answers a request without the credential")
		case status != http.StatusUnauthorized || !strings.HasPrefix(header.Get("WWW-Authenticate"), "Basic "):
			last = fmt.Errorf("a request without the credential was answered with the status %d", status)
		default:
			status, _, err = r.request(limited, http.MethodGet, "/v2/", true, nil)
			switch {
			case err != nil:
				last = err
			case status == http.StatusOK:
				return nil
			default:
				last = fmt.Errorf("a request with the credential was answered with the status %d", status)
			}
		}
		select {
		case <-limited.Done():
			if ctx.Err() != nil {
				return context.Cause(ctx)
			}
			return fmt.Errorf("the registry was not ready within %s: %w", readyLimit, last)
		case <-time.After(pollInterval):
		}
	}
}

// The media types of a top-level descriptor (IMG-007).
const (
	mediaOCIIndex    = "application/vnd.oci.image.index.v1+json"
	mediaOCIManifest = "application/vnd.oci.image.manifest.v1+json"
	mediaDockerList  = "application/vnd.docker.distribution.manifest.list.v2+json"
	mediaDockerImage = "application/vnd.docker.distribution.manifest.v2+json"
)

// confirm checks a push (IMG-026): the registry holds the digest, the
// version tag names it, and the image is the pushed one. With the
// containerd image store the image ID is the digest; with the other image
// store it is the digest of the configuration that the manifest names.
func (r *LocalRegistry) confirm(ctx context.Context, image, version, digest, imageID string) error {
	accept := map[string]string{"Accept": strings.Join([]string{mediaOCIIndex, mediaOCIManifest, mediaDockerList, mediaDockerImage}, ", ")}
	status, _, body, err := r.exchange(ctx, http.MethodGet, "/v2/"+image+"/manifests/"+digest, true, accept)
	if err != nil {
		return err
	}
	if status != http.StatusOK {
		return fmt.Errorf("the registry answered the digest %s with the status %d", digest, status)
	}
	status, header, err := r.request(ctx, http.MethodHead, "/v2/"+image+"/manifests/"+version, true, accept)
	if err != nil {
		return err
	}
	if named := header.Get("Docker-Content-Digest"); status != http.StatusOK || named != digest {
		return fmt.Errorf("the tag %s names %q with the status %d, not %s", version, named, status, digest)
	}
	if digest == imageID {
		return nil
	}
	var manifest struct {
		MediaType string `json:"mediaType"`
		Config    struct {
			Digest string `json:"digest"`
		} `json:"config"`
	}
	if err := json.Unmarshal(body, &manifest); err != nil {
		return fmt.Errorf("the manifest of %s cannot be read: %w", digest, err)
	}
	if manifest.Config.Digest != imageID {
		return fmt.Errorf("the pushed image %s is not the image %s that was built and checked", digest, imageID)
	}
	return nil
}
