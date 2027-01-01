package publish

import (
	"context"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/localdocker"
	"github.com/brmnl/starshift/internal/secret"
)

const (
	imageID     = "sha256:1111111111111111111111111111111111111111111111111111111111111111"
	otherDigest = "sha256:2222222222222222222222222222222222222222222222222222222222222222"
	configID    = "sha256:3333333333333333333333333333333333333333333333333333333333333333"
	repository  = "registry.example.com/acme/app"
	tag         = repository + ":1.0"
)

// fakeDocker answers as the docker program, from a registry that it keeps
// in memory: each tag names a digest, and each digest has raw bytes.
type fakeDocker struct {
	// tags maps a reference with a tag to a digest, and raw a reference
	// with a digest to the bytes of its manifest.
	tags map[string]string
	raw  map[string]string
	// pushes is the digest that a push reports and gives the tag; moved,
	// where set, is the digest that the tag names after the push.
	pushes string
	moved  string
	// failOn names a method that fails.
	failOn string
	// calls records each call, with its reference, and configs the
	// configuration directory of each.
	calls   []string
	configs []string
	// operator is the Docker configuration directory of the operator.
	operator string
}

func (d *fakeDocker) call(name, reference, config string) error {
	d.calls = append(d.calls, name+" "+reference)
	d.configs = append(d.configs, config)
	if d.failOn == name {
		return errors.New(name + " failed")
	}
	return nil
}

func (d *fakeDocker) Inspect(_ context.Context, reference, config, _ string) (localdocker.Descriptor, error) {
	if err := d.call("Inspect", reference, config); err != nil {
		return localdocker.Descriptor{}, err
	}
	digest, found := d.tags[reference]
	if !found {
		return localdocker.Descriptor{}, localdocker.ErrNoSuchTag
	}
	return localdocker.Descriptor{MediaType: "application/vnd.oci.image.index.v1+json", Digest: digest, Platforms: []string{"linux/amd64"}}, nil
}

func (d *fakeDocker) RawManifest(_ context.Context, reference, config, _ string) ([]byte, error) {
	if err := d.call("RawManifest", reference, config); err != nil {
		return nil, err
	}
	raw, found := d.raw[reference]
	if !found {
		return nil, localdocker.ErrNoSuchTag
	}
	return []byte(raw), nil
}

func (d *fakeDocker) TagImage(_ context.Context, image, reference string) error {
	return d.call("TagImage", image+" "+reference, "")
}

func (d *fakeDocker) Push(_ context.Context, reference, config, _ string) (string, error) {
	if err := d.call("Push", reference, config); err != nil {
		return "", err
	}
	d.tags[reference] = d.pushes
	if d.moved != "" {
		d.tags[reference] = d.moved
	}
	if _, found := d.raw[repository+"@"+d.pushes]; !found {
		d.raw[repository+"@"+d.pushes] = `{}`
	}
	return d.pushes, nil
}

func (d *fakeDocker) CurrentContext(context.Context) (string, error) {
	if err := d.call("CurrentContext", "", ""); err != nil {
		return "", err
	}
	return "desktop", nil
}

func (d *fakeDocker) ConfigDir() string { return d.operator }

func newDocker() *fakeDocker {
	return &fakeDocker{tags: map[string]string{}, raw: map[string]string{}, pushes: imageID}
}

func target(t *testing.T, store localdocker.ImageStore) Target {
	t.Helper()
	return Target{Registry: "registry.example.com", Repository: repository, Version: "1.0", Runtime: t.TempDir(), Store: store}
}

// A version tag that does not exist is looked up, the image is named by
// the tag and pushed, and the push is confirmed: the registry holds the
// digest, the tag names it, and it is the built image, by the digest with
// the containerd image store and by the configuration of the manifest
// with the other image store.
//
// Spec: IMG-025, IMG-026
func TestPublish(t *testing.T) {
	tests := []struct {
		name  string
		store localdocker.ImageStore
		id    string
		raw   string
		calls []string
	}{
		{
			name: "containerd_image_store", store: localdocker.StoreContainerd, id: imageID,
			calls: []string{"Inspect " + tag, "TagImage " + imageID + " " + tag, "Push " + tag, "RawManifest " + repository + "@" + imageID, "Inspect " + tag},
		},
		{
			name: "classic_image_store", store: localdocker.StoreClassic, id: configID, raw: `{"config":{"digest":"` + configID + `"}}`,
			calls: []string{"Inspect " + tag, "TagImage " + configID + " " + tag, "Push " + tag, "RawManifest " + repository + "@" + imageID, "Inspect " + tag, "RawManifest " + repository + "@" + imageID},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := newDocker()
			if tt.raw != "" {
				d.raw[repository+"@"+imageID] = tt.raw
			}
			p, err := New(t.Context(), d, target(t, tt.store))
			if err != nil {
				t.Fatalf("New: got error %v, want none", err)
			}
			got, err := p.Publish(t.Context(), tt.id)
			if err != nil {
				t.Fatalf("Publish: got error %v, want none", err)
			}
			want := Published{Digest: imageID, MediaType: "application/vnd.oci.image.index.v1+json", Platforms: []string{"linux/amd64"}, Reference: repository + "@" + imageID}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("Publish: got %+v, want %+v", got, want)
			}
			if !reflect.DeepEqual(d.calls, tt.calls) {
				t.Errorf("calls:\n got %q\nwant %q", d.calls, tt.calls)
			}
			for _, config := range d.configs {
				if config != "" {
					t.Errorf("configuration directory: got %q, want none without declared credentials", config)
				}
			}
		})
	}
}

// A version tag that exists is never moved (IMG-025): one that names the
// built image is used without a push, one that names another image is a
// ConflictError, and one that cannot be looked up is an Error; in both
// cases nothing is pushed.
//
// Spec: IMG-025, IMG-027
func TestPublish_ExistingTag(t *testing.T) {
	tests := []struct {
		name     string
		digest   string
		failOn   string
		existing bool
		conflict bool
		failed   bool
	}{
		{name: "same_image", digest: imageID, existing: true},
		{name: "other_image", digest: otherDigest, conflict: true},
		{name: "lookup_that_fails", digest: imageID, failOn: "Inspect", failed: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := newDocker()
			d.tags[tag] = tt.digest
			d.failOn = tt.failOn
			p, err := New(t.Context(), d, target(t, localdocker.StoreContainerd))
			if err != nil {
				t.Fatalf("New: got error %v, want none", err)
			}
			got, err := p.Publish(t.Context(), imageID)
			var conflict *ConflictError
			var failure *Error
			switch {
			case tt.conflict:
				if !errors.As(err, &conflict) || conflict.Digest != otherDigest || conflict.Tag != tag || conflict.ImageID != imageID {
					t.Fatalf("Publish: got error %v, want a ConflictError that names the tag, its digest and the image", err)
				}
			case tt.failed:
				if !errors.As(err, &failure) || failure.Pushed {
					t.Fatalf("Publish: got error %v, want an Error before the push", err)
				}
			case err != nil:
				t.Fatalf("Publish: got error %v, want none", err)
			}
			if got.Existing != tt.existing {
				t.Errorf("Existing: got %v, want %v", got.Existing, tt.existing)
			}
			for _, call := range d.calls {
				if strings.HasPrefix(call, "Push") || strings.HasPrefix(call, "TagImage") {
					t.Errorf("calls: got %q, want no tag and no push", d.calls)
				}
			}
			if d.tags[tag] != tt.digest {
				t.Errorf("tag: got %s, want it unchanged at %s", d.tags[tag], tt.digest)
			}
		})
	}
}

// The check after the push fails when the tag names another digest, as
// after a push of another publisher, and when the pushed image is not the
// built one; the Error states that the push had completed.
//
// Spec: IMG-025, IMG-026
func TestPublish_NotConfirmed(t *testing.T) {
	tests := []struct {
		name   string
		moved  string
		pushes string
		reason string
	}{
		{name: "tag_moved", moved: otherDigest, pushes: imageID, reason: "another publisher"},
		{name: "other_image", pushes: otherDigest, reason: "is not the image"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := newDocker()
			d.moved, d.pushes = tt.moved, tt.pushes
			p, err := New(t.Context(), d, target(t, localdocker.StoreContainerd))
			if err != nil {
				t.Fatalf("New: got error %v, want none", err)
			}
			_, err = p.Publish(t.Context(), imageID)
			var failure *Error
			if !errors.As(err, &failure) || !failure.Pushed || !strings.Contains(err.Error(), tt.reason) {
				t.Fatalf("Publish: got error %v, want an Error after the push that states %q", err, tt.reason)
			}
		})
	}
}

// Declared credentials reach every program through a temporary Docker
// configuration directory in the runtime directory: mode 0700, a file
// config.json with the mode 0600 that holds them for the address of the
// registry alone, Docker Hub under its key, and links to the contexts,
// the plugins and the builders of the operator. Close removes it.
//
// Spec: IMG-030, SCT-022, SEC-026
func TestNew_Credentials(t *testing.T) {
	tests := []struct {
		name     string
		registry string
		username secret.Value
		key      string
		pair     string
	}{
		{name: "registry", registry: "registry.example.com", username: secret.New([]byte("ci")), key: "registry.example.com", pair: "ci:token"},
		{name: "docker_hub", registry: "docker.io", username: secret.New([]byte("ci")), key: hubKey, pair: "ci:token"},
		{name: "no_user_name", registry: "registry.example.com", key: "registry.example.com", pair: ":token"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := newDocker()
			d.operator = t.TempDir()
			for _, name := range []string{"contexts", "cli-plugins"} {
				if err := os.Mkdir(filepath.Join(d.operator, name), 0o700); err != nil {
					t.Fatalf("create the directory %s of the operator: %v", name, err)
				}
			}
			settings := target(t, localdocker.StoreContainerd)
			settings.Registry, settings.Username, settings.Password = tt.registry, tt.username, secret.New([]byte("token"))
			p, err := New(t.Context(), d, settings)
			if err != nil {
				t.Fatalf("New: got error %v, want none", err)
			}
			info, err := os.Stat(p.config)
			if err != nil || info.Mode().Perm() != 0o700 || filepath.Dir(p.config) != settings.Runtime {
				t.Fatalf("directory: got %v and %v, want a directory of the runtime directory with the mode 0700", info, err)
			}
			file := filepath.Join(p.config, "config.json")
			content, err := os.ReadFile(file) //nolint:gosec // The file lies in the temporary directory of the test.
			if err != nil {
				t.Fatalf("read config.json: %v", err)
			}
			want := `{"auths":{"` + tt.key + `":{"auth":"` + base64.StdEncoding.EncodeToString([]byte(tt.pair)) + `"}}}` + "\n"
			if string(content) != want {
				t.Errorf("config.json: got %q, want %q", content, want)
			}
			if info, err := os.Stat(file); err != nil || info.Mode().Perm() != 0o600 {
				t.Errorf("config.json: got %v and %v, want the mode 0600", info, err)
			}
			for _, name := range []string{"contexts", "cli-plugins"} {
				if target, err := os.Readlink(filepath.Join(p.config, name)); err != nil || target != filepath.Join(d.operator, name) {
					t.Errorf("link %s: got %q and %v, want the entry of the operator", name, target, err)
				}
			}
			// Buildx creates its directory itself where the operator has
			// none; a dangling link would make it fail (F-1113).
			if _, err := os.Lstat(filepath.Join(p.config, "buildx")); !os.IsNotExist(err) {
				t.Errorf("link buildx: got %v, want none for an entry that the operator does not have", err)
			}
			if _, _, err := p.Lookup(t.Context()); err != nil {
				t.Fatalf("Lookup: got error %v, want none", err)
			}
			if got := d.configs[len(d.configs)-1]; got != p.config {
				t.Errorf("configuration of the lookup: got %q, want %q", got, p.config)
			}
			folder := p.config
			if err := p.Close(); err != nil {
				t.Fatalf("Close: got error %v, want none", err)
			}
			if _, err := os.Lstat(folder); !os.IsNotExist(err) {
				t.Errorf("after Close: got %v, want no directory", err)
			}
			if err := p.Close(); err != nil {
				t.Errorf("second Close: got error %v, want none", err)
			}
		})
	}
}

// A failure while the directory is prepared leaves nothing behind.
//
// Spec: SEC-026
func TestNew_Failure(t *testing.T) {
	d := newDocker()
	d.failOn = "CurrentContext"
	settings := target(t, localdocker.StoreContainerd)
	settings.Password = secret.New([]byte("token"))
	if _, err := New(t.Context(), d, settings); err == nil {
		t.Fatalf("New: got no error, want one")
	}
	entries, err := os.ReadDir(settings.Runtime)
	if err != nil || len(entries) != 0 {
		t.Errorf("runtime directory: got %v and %v, want it empty", entries, err)
	}
}
