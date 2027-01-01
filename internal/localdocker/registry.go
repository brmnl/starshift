package localdocker

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// The functions of this file run the local registry and push to it
// (docs/spec/03-build-and-images.md, IMG-033). Unlike the queries of
// doctor they change the Docker Engine of the operator machine: they
// create, start, restart and remove the container of the local registry,
// copy its configuration into it, pull its image, tag an image for the
// push and remove that tag again. Every value is one argument of its own,
// after "--" where it is an operand, and none is interpreted by a shell.

const (
	// TransferTimeout limits a pull of the image of the local registry and
	// a push to it. Both are transfers on the operator machine, which the
	// limit of the invocation (--timeout) ends as well.
	TransferTimeout = 30 * time.Minute
	// stopTimeout is the time in seconds that the registry has to end
	// before a restart kills it.
	stopTimeout = "10"
	// operationLabel is the label that names the operation that created
	// the container (docs/spec/00-overview.md, section 4.4).
	operationLabel = "dev.starshift.operation"
)

// ErrNoSuchImage reports that the local image store holds no image under
// a reference.
var ErrNoSuchImage = errors.New("the local image store holds no such image")

// RegistryContainer is the container of the local registry as the caller
// asks for it.
type RegistryContainer struct {
	// Name is the name of the container, starshift-transfer-<operation>.
	Name string
	// Image is the reference of the image of the registry, with its
	// digest.
	Image string
	// Operation is the operation identifier, the value of the label
	// dev.starshift.operation.
	Operation string
	// Port is the port on 127.0.0.1 of the operator machine on which the
	// registry is published.
	Port int
	// ContainerPort is the port on which the registry listens in the
	// container.
	ContainerPort int
}

// CreateRegistry creates the container of the local registry without
// starting it. The container publishes its port on 127.0.0.1 alone, gets
// no capability and cannot gain privileges, and its image is not pulled:
// the caller provides it first (ProvideImage).
func (c *Client) CreateRegistry(ctx context.Context, spec RegistryContainer) error {
	a, err := c.run(ctx, invocation{arguments: []string{
		"container", "create",
		"--name", spec.Name,
		"--label", operationLabel + "=" + spec.Operation,
		"--publish", "127.0.0.1:" + strconv.Itoa(spec.Port) + ":" + strconv.Itoa(spec.ContainerPort),
		"--pull", "never",
		"--restart", "no",
		"--cap-drop", "ALL",
		"--security-opt", "no-new-privileges",
		"--", spec.Image,
	}})
	if err != nil {
		return err
	}
	if a.failed {
		return a.failure()
	}
	return nil
}

// CopyInto unpacks a tar archive into a directory of a container, which
// may be created and not started. The archive is read from archive; no
// file of the operator machine takes part.
func (c *Client) CopyInto(ctx context.Context, container, directory string, archive io.Reader) error {
	a, err := c.run(ctx, invocation{arguments: []string{"container", "cp", "--", "-", container + ":" + directory}, stdin: archive})
	if err != nil {
		return err
	}
	if a.failed {
		return a.failure()
	}
	return nil
}

// StartContainer starts a container.
func (c *Client) StartContainer(ctx context.Context, container string) error {
	return c.change(ctx, "container", "start", "--", container)
}

// RestartContainer stops a container, which has ten seconds to end, and
// starts it again.
func (c *Client) RestartContainer(ctx context.Context, container string) error {
	return c.change(ctx, "container", "restart", "--timeout", stopTimeout, "--", container)
}

// RemoveContainer removes a container with its anonymous volumes, also
// when it runs. A container that does not exist is no error.
func (c *Client) RemoveContainer(ctx context.Context, container string) error {
	return c.change(ctx, "container", "rm", "--force", "--volumes", "--", container)
}

// change runs a command that changes something and has no result.
func (c *Client) change(ctx context.Context, arguments ...string) error {
	a, err := c.query(ctx, arguments)
	if err != nil {
		return err
	}
	if a.failed {
		return a.failure()
	}
	return nil
}

// Containers returns the names of the containers, running or not, whose
// name begins with prefix and that carry the label of an operation.
func (c *Client) Containers(ctx context.Context, prefix string) ([]string, error) {
	a, err := c.query(ctx, []string{"container", "ls", "--all", "--no-trunc", "--filter", "label=" + operationLabel, "--format", "{{.Names}}"})
	if err != nil {
		return nil, err
	}
	if a.failed {
		return nil, a.failure()
	}
	var names []string
	for line := range strings.Lines(a.stdout) {
		if name := strings.TrimSpace(line); strings.HasPrefix(name, prefix) {
			names = append(names, name)
		}
	}
	return names, nil
}

// imageDocument holds the members that are read of the JSON object that
// "docker image inspect --format {{json .}}" prints.
type imageDocument struct {
	ID       string
	RepoTags []string
}

// Image is what the local image store holds under a reference.
type Image struct {
	// ID is the image ID: with the containerd image store the digest of
	// the image index or manifest, otherwise the digest of the image
	// configuration (F-1105).
	ID string
	// Tags holds the tags of the image, each as repository:tag.
	Tags []string
}

// InspectImage returns the image that the local image store holds under
// a reference, an image ID or a name. The error is ErrNoSuchImage for a
// reference that names no image.
func (c *Client) InspectImage(ctx context.Context, reference string) (Image, error) {
	a, err := c.query(ctx, []string{"image", "inspect", "--format", "{{json .}}", "--", reference})
	if err != nil {
		return Image{}, err
	}
	if a.failed {
		if strings.Contains(strings.ToLower(a.message), "no such image") {
			return Image{}, ErrNoSuchImage
		}
		return Image{}, a.failure()
	}
	var document imageDocument
	if err := json.Unmarshal([]byte(a.stdout), &document); err != nil || !digestPattern.MatchString(document.ID) {
		return Image{}, a.misunderstood()
	}
	return Image{ID: document.ID, Tags: document.RepoTags}, nil
}

// ProvideImage pulls an image that the local image store does not hold,
// by its reference. An image that it holds is not pulled again.
func (c *Client) ProvideImage(ctx context.Context, reference string) error {
	if _, err := c.InspectImage(ctx, reference); !errors.Is(err, ErrNoSuchImage) {
		return err
	}
	a, err := c.run(ctx, invocation{arguments: []string{"image", "pull", "--quiet", "--", reference}, timeout: TransferTimeout})
	if err != nil {
		return err
	}
	if a.failed {
		return a.failure()
	}
	return nil
}

// TagImage gives an image of the local image store a further tag.
func (c *Client) TagImage(ctx context.Context, image, tag string) error {
	return c.change(ctx, "image", "tag", "--", image, tag)
}

// Untag removes a tag from the local image store. It refuses to remove
// the last name of an image, so that the image itself stays
// (docs/spec/03-build-and-images.md, IMG-023).
func (c *Client) Untag(ctx context.Context, tag string) error {
	image, err := c.InspectImage(ctx, tag)
	if err != nil {
		return err
	}
	if len(image.Tags) < 2 {
		return &QueryError{Query: Program + " image rm -- " + tag, Reason: "the tag is the last name of the image " + image.ID + ", which the local image store keeps"}
	}
	return c.change(ctx, "image", "rm", "--no-prune", "--", tag)
}

// pushedPattern matches the line with which a push ends, with both image
// stores (F-597): "<tag>: digest: sha256:<digest> size: <size>".
var pushedPattern = regexp.MustCompile(`(?m)^\S+: digest: (sha256:[0-9a-f]{64}) size: [0-9]+\s*$`)

// digestPattern matches a digest of SHA-256.
var digestPattern = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

// configured returns the variables that give the program a temporary
// Docker configuration directory and the context of the operator, or
// none where config is empty: the program then uses the configuration of
// the operator.
func configured(config, context string) []string {
	if config == "" {
		return nil
	}
	replaced := []string{"DOCKER_CONFIG=" + config}
	if context != "" {
		replaced = append(replaced, "DOCKER_CONTEXT="+context)
	}
	return replaced
}

// Push pushes an image by its tag and returns the digest that the push
// reports. With a directory config the push uses the Docker configuration
// of that directory, which holds the credentials of the push; with an
// empty config it uses the configuration of the operator. The Docker
// Engine is the one of the context that the operator selected: the
// variable DOCKER_CONTEXT names it to the program, which finds the
// contexts of the operator through the directory config (Contexts). The
// push is a transfer with the limit TransferTimeout.
func (c *Client) Push(ctx context.Context, tag, config, context string) (string, error) {
	replaced := configured(config, context)
	a, err := c.run(ctx, invocation{arguments: []string{"image", "push", "--", tag}, replaced: replaced, timeout: TransferTimeout})
	if err != nil {
		return "", err
	}
	if a.failed {
		return "", a.failure()
	}
	match := pushedPattern.FindAllStringSubmatch(a.stdout, -1)
	if len(match) == 0 {
		return "", a.misunderstood()
	}
	return match[len(match)-1][1], nil
}

// CurrentContext returns the name of the context of Docker that the
// program uses for the operator, "default" where none is selected.
func (c *Client) CurrentContext(ctx context.Context) (string, error) {
	a, err := c.query(ctx, []string{"context", "show"})
	if err != nil {
		return "", err
	}
	if a.failed {
		return "", a.failure()
	}
	name := strings.TrimSpace(a.stdout)
	if name == "" || strings.ContainsAny(name, " \t\n/\\") {
		return "", a.misunderstood()
	}
	return name, nil
}

// Contexts returns the directory in which the docker program of the
// operator keeps its contexts: contexts in the directory that
// DOCKER_CONFIG names, or in .docker of the home directory. It reads
// nothing; the directory may not exist.
func (c *Client) Contexts() string {
	config := c.ConfigDir()
	if config == "" {
		return ""
	}
	return filepath.Join(config, "contexts")
}

// ConfigDir returns the Docker configuration directory of the operator:
// the directory that DOCKER_CONFIG names, or .docker of the home
// directory, or the empty text where neither is known. It reads nothing;
// the directory may not exist.
func (c *Client) ConfigDir() string {
	if config := c.env.value("DOCKER_CONFIG"); config != "" {
		return config
	}
	home := c.env.value(variableHome)
	if home == "" {
		return ""
	}
	return filepath.Join(home, ".docker")
}

// value returns the value of a variable that the program receives, or the
// empty text.
func (e Environment) value(name string) string {
	for _, variable := range e.variables {
		if text, found := strings.CutPrefix(variable, name+"="); found {
			return text
		}
	}
	return ""
}
