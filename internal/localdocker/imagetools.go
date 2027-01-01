package localdocker

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
)

// The functions of this file ask a registry about an image, from the
// docker program and its Buildx plugin on the operator machine
// (docs/spec/03-build-and-images.md, IMG-004, IMG-025 to IMG-027). The
// plugin makes the connection to the registry itself, with the trust
// settings of the operator machine and the credentials of the Docker
// configuration that it is given (F-602, F-1111). Nothing is pulled and
// nothing is changed.

// ErrNoSuchTag reports that a registry holds no image under a reference:
// neither the tag nor, for a registry that tells the two apart, the
// repository (F-602, F-1111).
var ErrNoSuchTag = errors.New("the registry holds no image under the reference")

// Descriptor is what a registry states about the image that a reference
// names.
type Descriptor struct {
	// MediaType is the media type of the top-level descriptor: an image
	// index or an image manifest (IMG-007).
	MediaType string
	// Digest is the digest of the top-level descriptor, the release digest.
	Digest string
	// Platforms are the platforms of the entries of an image index, in the
	// form os/architecture, without the entries that are attestations. It
	// is empty for a single image manifest.
	Platforms []string
}

// inspectDocument holds the members that are read of what "docker buildx
// imagetools inspect --format {{json .Manifest}}" prints: the top-level
// descriptor with its digest and, for an image index, its entries
// (F-1111).
type inspectDocument struct {
	MediaType string `json:"mediaType"`
	Digest    string `json:"digest"`
	Manifests []struct {
		Platform *struct {
			OS           string `json:"os"`
			Architecture string `json:"architecture"`
			Variant      string `json:"variant"`
		} `json:"platform"`
		Annotations map[string]string `json:"annotations"`
	} `json:"manifests"`
}

// attestationType is the annotation of an entry of an image index that is
// an attestation (F-1111).
const attestationType = "vnd.docker.reference.type"

// Inspect asks the registry of a reference for the top-level descriptor
// that the reference names, with the Docker configuration of the
// directory config, or of the operator where config is empty. The error
// is ErrNoSuchTag for a reference that the registry does not hold, and
// otherwise an error of a query.
func (c *Client) Inspect(ctx context.Context, reference, config, context string) (Descriptor, error) {
	a, err := c.run(ctx, invocation{
		arguments: []string{"buildx", "imagetools", "inspect", "--format", "{{json .Manifest}}", "--", reference},
		replaced:  configured(config, context),
	})
	if err != nil {
		return Descriptor{}, err
	}
	if a.failed {
		if absent(a.message) {
			return Descriptor{}, ErrNoSuchTag
		}
		return Descriptor{}, a.failure()
	}
	var document inspectDocument
	if err := json.Unmarshal([]byte(a.stdout), &document); err != nil || !digestPattern.MatchString(document.Digest) {
		return Descriptor{}, a.misunderstood()
	}
	found := Descriptor{MediaType: word(document.MediaType), Digest: document.Digest}
	for _, entry := range document.Manifests {
		if entry.Platform == nil || entry.Annotations[attestationType] != "" {
			continue
		}
		platform := word(entry.Platform.OS + "/" + entry.Platform.Architecture)
		if entry.Platform.Variant != "" {
			platform += "/" + word(entry.Platform.Variant)
		}
		found.Platforms = append(found.Platforms, platform)
	}
	return found, nil
}

// absent reports whether the message of a failed inspection states that
// the registry holds no image under the reference: "<reference>: not
// found", or for a repository that does not exist on a registry that
// answers 401, "repository does not exist" (F-602, F-1111).
func absent(message string) bool {
	message = strings.ToLower(message)
	return strings.Contains(message, ": not found") || strings.Contains(message, "repository does not exist")
}

// RawManifest returns the bytes of the top-level descriptor that a
// reference names, as the registry holds them (F-1111), with the Docker
// configuration of the directory config, or of the operator where config
// is empty. The error is ErrNoSuchTag for a reference that the registry
// does not hold.
func (c *Client) RawManifest(ctx context.Context, reference, config, context string) ([]byte, error) {
	a, err := c.run(ctx, invocation{
		arguments: []string{"buildx", "imagetools", "inspect", "--raw", "--", reference},
		replaced:  configured(config, context),
	})
	if err != nil {
		return nil, err
	}
	if a.failed {
		if absent(a.message) {
			return nil, ErrNoSuchTag
		}
		return nil, a.failure()
	}
	return []byte(a.stdout), nil
}
