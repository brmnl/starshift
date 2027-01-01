// Package publish publishes a built image to its registry
// (docs/spec/03-build-and-images.md, IMG-025 to IMG-027, IMG-030): it
// looks the version tag up, pushes the image with the image ID recorded at
// the end of the build under that tag, and confirms that the registry
// holds what was pushed. It never moves a version tag that it finds.
//
// Every request to the registry is made by the docker program of the
// operator machine, through internal/localdocker: the tag lookup and the
// confirmation by its Buildx plugin (F-602, F-1111), the push by the
// Docker Engine (F-601). Declared credentials reach them through a
// temporary Docker configuration directory in the runtime directory of
// the invocation, which holds them for the address of the registry alone
// and is removed by Close (docs/spec/12-secrets.md, SCT-022;
// docs/spec/16-security.md, SEC-026). Without declared credentials the
// programs use the Docker configuration of the operator (IMG-030).
package publish

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/brmnl/starshift/internal/localdocker"
)

// Docker is the docker program of the operator machine, as a publication
// needs it. *localdocker.Client is one.
type Docker interface {
	Inspect(ctx context.Context, reference, config, context string) (localdocker.Descriptor, error)
	RawManifest(ctx context.Context, reference, config, context string) ([]byte, error)
	TagImage(ctx context.Context, image, tag string) error
	Push(ctx context.Context, tag, config, context string) (string, error)
	CurrentContext(ctx context.Context) (string, error)
	ConfigDir() string
}

// Secret is a secret value, as the credentials of a registry carry it.
// *secret.Value is one.
type Secret interface {
	Reveal() []byte
	IsZero() bool
}

// Target is the repository and the version tag of a publication.
type Target struct {
	// Registry is the registry address of the repository.
	Registry string
	// Repository is the repository, with its registry address.
	Repository string
	// Version is the version, the tag of the publication.
	Version string
	// Username and Password are the credentials that the configuration
	// declares for the registry, or nil where it declares none.
	Username Secret
	Password Secret
	// Runtime is the runtime directory of the invocation.
	Runtime string
	// Store is the image store of the Docker Engine of the operator
	// machine, which decides how a pushed image is compared with the
	// checked one (IMG-026).
	Store localdocker.ImageStore
}

// Tag returns the reference of the version tag, <repository>:<version>.
func (t Target) Tag() string {
	return t.Repository + ":" + t.Version
}

// Published is an image that its registry holds under the version tag.
type Published struct {
	// Digest is the release digest (IMG-007).
	Digest string
	// MediaType is the media type of the top-level descriptor.
	MediaType string
	// Platforms are the platforms of an image index, without attestations;
	// empty for a single image manifest.
	Platforms []string
	// Reference is <repository>@<digest>.
	Reference string
	// Existing states that the tag existed before this invocation: nothing
	// was pushed.
	Existing bool
}

// ConflictError reports a version tag that names another image than the
// one that was built and checked (IMG-025). Nothing was pushed, and the
// tag is unchanged.
type ConflictError struct {
	// Tag is the version tag, <repository>:<version>.
	Tag string
	// Digest is the digest that the tag names.
	Digest string
	// ImageID is the image ID of the built image.
	ImageID string
}

// Error states the tag, its digest and the built image.
func (e *ConflictError) Error() string {
	return "the tag " + e.Tag + " names the image " + e.Digest + ", not the built image " + e.ImageID
}

// Error reports a step of a publication that failed: the lookup of the
// tag, the push or its confirmation.
type Error struct {
	// Step names what failed.
	Step string
	// Pushed states that the push had completed: the tag may name the
	// pushed image.
	Pushed bool
	// Err is the cause.
	Err error
}

// Error states the step and the cause.
func (e *Error) Error() string {
	return e.Step + ": " + e.Err.Error()
}

// Unwrap returns the cause.
func (e *Error) Unwrap() error {
	return e.Err
}

// Publisher publishes the images of one repository. Its methods are used
// by one goroutine, and Close removes what it created.
type Publisher struct {
	docker Docker
	target Target
	// config is the path of the temporary Docker configuration directory,
	// and folder its name in the runtime directory; both are empty without
	// declared credentials.
	config string
	folder string
	// context is the context of Docker of the operator, which the programs
	// use with the temporary directory.
	context string
}

// New returns a Publisher for the target. With declared credentials it
// creates the temporary Docker configuration directory. The error is an
// *Error.
func New(ctx context.Context, docker Docker, target Target) (*Publisher, error) {
	p := &Publisher{docker: docker, target: target}
	if held(target.Password) {
		if err := p.prepareConfig(ctx); err != nil {
			return nil, errors.Join(&Error{Step: "prepare the Docker configuration of the registry " + target.Registry, Err: err}, p.Close())
		}
	}
	return p, nil
}

// held reports whether a secret holds a value.
func held(s Secret) bool {
	return s != nil && !s.IsZero()
}

// Lookup looks the version tag up in the registry (IMG-027). It returns
// the image that the tag names and true, or false for a tag that does
// not exist; a repository that does not exist counts as absent. The error
// is an *Error for a tag that could not be looked up.
func (p *Publisher) Lookup(ctx context.Context) (Published, bool, error) {
	descriptor, err := p.docker.Inspect(ctx, p.target.Tag(), p.config, p.context)
	switch {
	case errors.Is(err, localdocker.ErrNoSuchTag):
		return Published{}, false, nil
	case err != nil:
		return Published{}, false, &Error{Step: "look up the tag " + p.target.Tag(), Err: err}
	}
	return p.published(descriptor, true), true, nil
}

// published returns the image of a descriptor.
func (p *Publisher) published(descriptor localdocker.Descriptor, existing bool) Published {
	return Published{
		Digest:    descriptor.Digest,
		MediaType: descriptor.MediaType,
		Platforms: descriptor.Platforms,
		Reference: p.target.Repository + "@" + descriptor.Digest,
		Existing:  existing,
	}
}

// Publish publishes the built image with the image ID imageID under the
// version tag (IMG-025, IMG-026). It looks the tag up first: a tag that
// names the built image is used as it is, and one that names another
// image is a *ConflictError, with nothing pushed. Otherwise it gives the
// image the name of the tag in the local image store, pushes it, and
// confirms that the registry holds the reported digest, that the tag
// names it, and that it is the built image. Other errors are an *Error.
func (p *Publisher) Publish(ctx context.Context, imageID string) (Published, error) {
	found, exists, err := p.Lookup(ctx)
	if err != nil {
		return Published{}, err
	}
	if exists {
		same, err := p.checked(ctx, found.Digest, imageID)
		if err != nil {
			return Published{}, &Error{Step: "compare the tag " + p.target.Tag() + " with the built image", Err: err}
		}
		if !same {
			return Published{}, &ConflictError{Tag: p.target.Tag(), Digest: found.Digest, ImageID: imageID}
		}
		return found, nil
	}
	tag := p.target.Tag()
	// The push names the image by its tag: the tag is set again to the
	// image ID of the build, which a later build of the same version may
	// have moved in the local image store.
	if err := p.docker.TagImage(ctx, imageID, tag); err != nil {
		return Published{}, &Error{Step: "name the image " + imageID + " " + tag, Err: err}
	}
	digest, err := p.docker.Push(ctx, tag, p.config, p.context)
	if err != nil {
		return Published{}, &Error{Step: "push " + tag, Err: err}
	}
	confirmed, err := p.confirm(ctx, digest, imageID)
	if err != nil {
		return Published{}, &Error{Step: "confirm the push of " + tag, Pushed: true, Err: err}
	}
	return confirmed, nil
}

// confirm checks a push (IMG-026): the registry holds the digest, the
// version tag names it, and the image is the built one.
func (p *Publisher) confirm(ctx context.Context, digest, imageID string) (Published, error) {
	if _, err := p.docker.RawManifest(ctx, p.target.Repository+"@"+digest, p.config, p.context); err != nil {
		return Published{}, fmt.Errorf("the registry does not serve %s@%s: %w", p.target.Repository, digest, err)
	}
	descriptor, err := p.docker.Inspect(ctx, p.target.Tag(), p.config, p.context)
	if err != nil {
		return Published{}, fmt.Errorf("look the tag up again: %w", err)
	}
	if descriptor.Digest != digest {
		return Published{}, fmt.Errorf("the tag names %s, not the pushed %s; another publisher pushed the same tag, which must be corrected", descriptor.Digest, digest)
	}
	same, err := p.checked(ctx, digest, imageID)
	if err != nil {
		return Published{}, err
	}
	if !same {
		return Published{}, fmt.Errorf("the pushed image %s is not the image %s that was built and checked", digest, imageID)
	}
	return p.published(descriptor, false), nil
}

// checked reports whether the image with the digest in the registry is
// the built image with the image ID (IMG-026): with the containerd image
// store the digest is the image ID, and with the other image store the
// image configuration that the manifest names has the image ID as its
// digest.
func (p *Publisher) checked(ctx context.Context, digest, imageID string) (bool, error) {
	if digest == imageID {
		return true, nil
	}
	if p.target.Store == localdocker.StoreContainerd {
		return false, nil
	}
	raw, err := p.docker.RawManifest(ctx, p.target.Repository+"@"+digest, p.config, p.context)
	if err != nil {
		return false, err
	}
	var manifest struct {
		Config struct {
			Digest string `json:"digest"`
		} `json:"config"`
	}
	if err := json.Unmarshal(raw, &manifest); err != nil {
		return false, fmt.Errorf("the manifest of %s cannot be read: %w", digest, err)
	}
	return manifest.Config.Digest == imageID, nil
}

// Close removes the temporary Docker configuration directory. A second
// call does nothing.
func (p *Publisher) Close() error {
	if p.folder == "" {
		return nil
	}
	if err := removeFolder(p.target.Runtime, p.folder); err != nil {
		return fmt.Errorf("remove the temporary Docker configuration directory: %w", err)
	}
	p.folder, p.config = "", ""
	return nil
}

// linked returns the entries of the Docker configuration directory of the
// operator that the temporary directory links to, so that the programs find the
// contexts, the plugins and the builders of the operator: the engine of
// the selected context, the Buildx plugin where the operator installed it
// there, and the builder that Buildx selects.
func linked() []string {
	return []string{"contexts", "cli-plugins", "buildx"}
}

// hubKey is the key under which the Docker configuration file holds the
// credentials of Docker Hub.
const hubKey = "https://index.docker.io/v1/"

// prepareConfig creates the temporary Docker configuration directory in
// the runtime directory: mode 0700, a file config.json with the mode 0600
// that holds the declared credentials for the address of the registry
// alone, and links to the entries of linked of the configuration
// directory of the operator.
func (p *Publisher) prepareConfig(ctx context.Context) error {
	current, err := p.docker.CurrentContext(ctx)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(p.target.Runtime)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }() // Every file was closed before.
	folder := "docker-" + strings.ToLower(rand.Text())
	if err := root.Mkdir(folder, 0o700); err != nil {
		return err
	}
	p.folder = folder
	if err := root.Chmod(folder, 0o700); err != nil {
		return err
	}
	key := p.target.Registry
	if key == "docker.io" {
		key = hubKey
	}
	document := dockerConfig(key, p.target.Username, p.target.Password)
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
	// Only an entry that exists is linked: Buildx creates its directory
	// where the link would dangle, and fails on a link (F-1113).
	for _, name := range existing(p.docker.ConfigDir()) {
		if err := root.Symlink(filepath.Join(p.docker.ConfigDir(), name), folder+"/"+name); err != nil {
			return err
		}
	}
	p.config = filepath.Join(p.target.Runtime, folder)
	p.context = current
	return nil
}

// existing returns the entries of linked that the Docker configuration
// directory of the operator holds as directories. A directory that
// cannot be read holds none.
func existing(operator string) []string {
	if operator == "" {
		return nil
	}
	var found []string
	for _, name := range linked() {
		// The operator may keep an entry as a link to another directory,
		// such as the plugins of a package.
		if info, err := os.Stat(filepath.Join(operator, name)); err == nil && info.IsDir() {
			found = append(found, name)
		}
	}
	return found
}

// dockerConfig returns the Docker configuration file with the credentials
// for one key. It is built from bytes, so that no credential passes
// through formatting. A key is a registry address, which holds no
// character that JSON escapes.
func dockerConfig(key string, username, password Secret) []byte {
	var pair []byte
	if held(username) {
		pair = append(pair, username.Reveal()...)
	}
	pair = append(pair, ':')
	pair = append(pair, password.Reveal()...)
	defer clear(pair)
	auth := make([]byte, base64.StdEncoding.EncodedLen(len(pair)))
	base64.StdEncoding.Encode(auth, pair)
	document := []byte(`{"auths":{"` + key + `":{"auth":"`)
	document = append(document, auth...)
	clear(auth)
	return append(document, `"}}}`+"\n"...)
}

// removeFolder removes a folder of the runtime directory with its
// content. A folder that does not exist is no error.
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
