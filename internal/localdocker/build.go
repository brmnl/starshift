package localdocker

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// BuildTimeout limits one build. The limit of the invocation (--timeout)
// ends a build as well.
const BuildTimeout = 2 * time.Hour

// BuildRequest is one build of an image with Buildx
// (docs/spec/03-build-and-images.md, IMG-013, IMG-016, IMG-017, IMG-023).
type BuildRequest struct {
	// Builder is build.builder, or empty for the builder that Buildx
	// selects by default.
	Builder string
	// Context is the absolute path of the build context, and Dockerfile
	// the absolute path of the Dockerfile.
	Context    string
	Dockerfile string
	// Target is build.target, or empty for the last stage.
	Target string
	// Args and Labels are build.args and the labels of the image, the
	// labels of IMG-010 among them.
	Args   map[string]string
	Labels map[string]string
	// Platforms are passed explicitly, always (IMG-017).
	Platforms []string
	// Tag is the name that the image gets in the local image store,
	// <repository>:<version>.
	Tag string
	// NoCache and Pull are the options --no-cache and --pull.
	NoCache bool
	Pull    bool
	// Provenance is build.provenance as Buildx takes it, or empty for the
	// default of the builder; SBOM is build.sbom.
	Provenance string
	SBOM       bool
	// Metadata is the path of the file into which Buildx writes what it
	// built. It lies in the runtime directory of the invocation.
	Metadata string
	// Output receives what the build prints, as it is produced.
	Output io.Writer
}

// arguments returns the argument list of the build. Every value of the
// configuration is one argument of its own, and the build context is the
// one operand, after "--".
func (r BuildRequest) arguments() []string {
	arguments := []string{"buildx", "build", "--load", "--progress", "plain"}
	if r.Builder != "" {
		arguments = append(arguments, "--builder", r.Builder)
	}
	arguments = append(arguments, "--file", r.Dockerfile, "--platform", strings.Join(r.Platforms, ","), "--tag", r.Tag, "--metadata-file", r.Metadata)
	if r.Target != "" {
		arguments = append(arguments, "--target", r.Target)
	}
	for _, name := range sortedKeys(r.Args) {
		arguments = append(arguments, "--build-arg", name+"="+r.Args[name])
	}
	for _, name := range sortedKeys(r.Labels) {
		arguments = append(arguments, "--label", name+"="+r.Labels[name])
	}
	if r.NoCache {
		arguments = append(arguments, "--no-cache")
	}
	if r.Pull {
		arguments = append(arguments, "--pull")
	}
	if r.Provenance != "" {
		arguments = append(arguments, "--provenance="+r.Provenance)
	}
	if r.SBOM {
		arguments = append(arguments, "--sbom=true")
	}
	return append(arguments, "--", r.Context)
}

// sortedKeys returns the keys of a map in ascending order.
func sortedKeys(values map[string]string) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}

// metadataDocument holds the members that are read of the metadata file
// of Buildx (F-1106).
type metadataDocument struct {
	Digest       string `json:"containerimage.digest"`
	ConfigDigest string `json:"containerimage.config.digest"`
}

// Build builds an image into the local image store and returns its image
// ID: with the containerd image store the digest of the image index or
// manifest, and otherwise the digest of the image configuration, as the
// metadata file of Buildx states them (F-1105, F-1106). What the build
// prints goes to the output of the request.
func (c *Client) Build(ctx context.Context, r BuildRequest, store ImageStore) (string, error) {
	output := r.Output
	if output == nil {
		output = io.Discard
	}
	a, err := c.run(ctx, invocation{
		arguments: r.arguments(),
		timeout:   BuildTimeout,
		output:    output,
		shown:     Program + " buildx build",
	})
	if err != nil {
		return "", err
	}
	if a.failed {
		return "", a.failure()
	}
	root, err := os.OpenRoot(filepath.Dir(r.Metadata))
	if err != nil {
		return "", err
	}
	data, err := root.ReadFile(filepath.Base(r.Metadata))
	if closeErr := root.Close(); err == nil && closeErr != nil {
		err = closeErr
	}
	if err != nil {
		return "", &QueryError{Query: a.query, Reason: "the metadata file of the build cannot be read: " + shown(err.Error())}
	}
	var document metadataDocument
	if err := json.Unmarshal(data, &document); err != nil {
		return "", &QueryError{Query: a.query, Reason: "the metadata file of the build was not understood"}
	}
	id := document.Digest
	if store == StoreClassic {
		id = document.ConfigDigest
	}
	if !digestPattern.MatchString(id) {
		return "", &QueryError{Query: a.query, Reason: "the metadata file of the build names no image ID"}
	}
	return id, nil
}
