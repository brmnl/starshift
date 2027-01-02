//go:build integration

package stream_test

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/engine/fault"
	"github.com/brmnl/starshift/internal/engine/model"
	"github.com/brmnl/starshift/internal/engine/stream"
	"github.com/brmnl/starshift/internal/secret"
	"github.com/brmnl/starshift/internal/testserver"
	"github.com/brmnl/starshift/internal/transport"
)

const (
	// requestTimeout is the deadline of one request that does not stream
	// (HST-038).
	requestTimeout = 30 * time.Second
	// shortLimit is the deadline of a request that a situation lets pass.
	shortLimit = 2 * time.Second

	// missingID is an identifier that no object of an engine has.
	missingID = "0000000000000000000000000000000000000000000000000000000000000000"

	// The images of the situations. Both engines hold them under the same
	// references.
	runImage   = "contract-run:1"
	dataImage  = "contract-data:1"
	spareImage = "contract-spare:1"
	spareAlias = "contract-spare:2"

	// The programs of the images.
	sleep = "/usr/bin/sleep"
	shell = "/usr/bin/sh"

	// label marks every object that a situation creates.
	label = "dev.starshift.contract"

	// The repository of the images that the registry of a world holds, and
	// their tags: an image without a health check, one whose health check
	// has a start period, one whose health check has none, one whose
	// health check is switched off, one with labels, and an image index
	// that names the first image.
	repository = "contract/web"
	tagPlain   = "plain"
	tagPeriod  = "period"
	tagCheck   = "check"
	tagNone    = "none"
	tagLabels  = "labels"
	tagIndex   = "index"

	// modelRegistry is the address of the registry of the model.
	modelRegistry = "registry.example.com:5000"
	// refusedRegistry is the address of a registry that refuses every
	// connection: a port of the server itself on which nothing listens.
	refusedRegistry = "127.0.0.1:1"
	// absentDigest is a digest that no registry holds.
	absentDigest = "sha256:" + missingID

	// kernelFile holds the release of the kernel of the machine, which a
	// test server shares.
	kernelFile = "/proc/sys/kernel/osrelease"
)

// platform returns the platform of the images of the situations: the one
// of the machine.
func platform() string { return "linux/" + runtime.GOARCH }

// instructions returns the Dockerfile instructions of the images that the
// registry of a world holds, by their tags.
func instructions() map[string][]string {
	return map[string][]string{
		tagPlain:  nil,
		tagPeriod: {"HEALTHCHECK --start-period=5s --interval=7s CMD /usr/bin/true"},
		tagCheck:  {"HEALTHCHECK CMD /usr/bin/true"},
		tagNone:   {"HEALTHCHECK NONE"},
		tagLabels: {"LABEL org.example.kept=image org.example.replaced=image"},
	}
}

// imageLabels returns the labels of the image with the tag "labels".
func imageLabels() map[string]string {
	return map[string]string{"org.example.kept": "image", "org.example.replaced": "image"}
}

// imagesScript makes the images of the situations on the test server from
// three programs of the server and the libraries that they load, so no
// registry is contacted.
const imagesScript = `set -eu
directory="$(mktemp -d)"
libraries="$(for program in sleep sh cat; do ldd "/usr/bin/$program"; done | grep -o '/[^ ]*' | sort -u | sed 's|^/||')"
tar -c -h -C / -f "$directory/files.tar" usr/bin/sleep usr/bin/sh usr/bin/cat $libraries
docker import "$directory/files.tar" contract-run:1 > /dev/null
docker import --change 'VOLUME /data' "$directory/files.tar" contract-data:1 > /dev/null
docker import --change 'LABEL role=spare' "$directory/files.tar" contract-spare:1 > /dev/null
docker tag contract-spare:1 contract-spare:2
rm -r "$directory"
`

// The commands of the containers and of the execs of the situations.
func sleeping() []string { return []string{sleep, "600"} }
func exiting() []string  { return []string{shell, "-c", "echo out; echo err >&2; exit 7"} }
func echoing() []string {
	return []string{shell, "-c", "/usr/bin/cat; echo ended >&2; exit 3"}
}

// placing prints the user identifiers of its process, real, effective,
// saved and of the file system, and its working directory.
func placing() []string {
	return []string{shell, "-c", `while read -r key values; do if [ "$key" = Uid: ]; then echo $values "$PWD"; fi; done < /proc/self/status`}
}
func absent() []string { return []string{"/no/such/program"} }

// execScript is what the processes of the execs of the situations do, for
// the model.
func execScript(command []string, stdin []byte) model.ExecResult {
	switch {
	case slices.Equal(command, echoing()):
		return model.ExecResult{Stdout: stdin, Stderr: []byte("ended\n"), Code: 3}
	case slices.Equal(command, absent()):
		// F-786.
		return model.ExecResult{Stdout: []byte("OCI runtime exec failed: exec failed: unable to start container process\r\n"), Code: 127, NotStarted: true}
	case slices.Equal(command, placing()):
		return model.ExecResult{Stdout: []byte("1234 1234 1234 1234 /usr/bin\n")}
	case slices.Equal(command, []string{sleep, "0"}):
		return model.ExecResult{}
	default:
		return model.ExecResult{Never: true}
	}
}

// modelImages puts the images of the situations into a model server, with
// processes that do what the programs of the real images do.
func modelImages(s *model.Server) {
	paths := map[string]engine.PathStat{
		"/usr/bin":       {Name: "bin", Mode: fs.ModeDir | 0o755},
		"/usr/bin/sleep": {Name: "sleep", Mode: 0o755},
	}
	process := model.Process{Exec: execScript}
	commands := map[string]model.Process{
		shell: {Exit: &model.Exit{Code: 7}, Output: []string{"out", "err"}},
	}
	s.AddImage(model.Image{Process: process, Commands: commands, Paths: paths}, runImage)
	s.AddImage(model.Image{Process: process, Commands: commands, Paths: paths, Volumes: []string{"/data"}}, dataImage)
	s.AddImage(model.Image{Process: process}, spareImage, spareAlias)
}

// modelRegistryImages puts the images of the registry of a world into the
// registry of a model server, each under its tag and under its digest, and
// returns the digests by the tags. The model computes no digest: each is
// one digit, 64 times.
func modelRegistryImages(s *model.Server) map[string]string {
	plain := model.Process{Exec: execScript}
	checked := model.Process{Health: engine.HealthHealthy, Exec: execScript}
	images := []struct {
		tag   string
		image model.Image
	}{
		{tagPlain, model.Image{Process: plain}},
		{tagPeriod, model.Image{Process: checked, StartPeriod: true}},
		{tagCheck, model.Image{Process: checked}},
		{tagNone, model.Image{Process: plain}},
		{tagLabels, model.Image{Process: plain, Labels: imageLabels()}},
		{tagIndex, model.Image{Process: plain}},
	}
	digests := map[string]string{}
	for i, published := range images {
		digests[published.tag] = "sha256:" + strings.Repeat(strconv.Itoa(i+1), 64)
		published.image.Platform = platform()
		references := []string{
			modelRegistry + "/" + repository + ":" + published.tag,
			modelRegistry + "/" + repository + "@" + digests[published.tag],
		}
		if published.tag == tagIndex {
			s.PublishIndex(published.image, references...)
			continue
		}
		s.Publish(published.image, references...)
	}
	s.RefuseRegistry(refusedRegistry)
	return digests
}

// world is one of the two engines of the contract tests: the Docker
// Engine of a test server through the client of this package, or the
// model server.
type world struct {
	name    string
	version string
	engine  engine.Engine
	// client is the engine as the client of this package, or nil for the
	// model.
	client *stream.Engine
	// server is the test server of the engine, or nil for the model.
	server *testserver.Server
	// host is the host name of the server of the engine.
	host string
	// registry is the address of the registry of the world, and digests
	// holds the digest of each image that it holds, by the tag.
	registry string
	digests  map[string]string
	// request returns the context of one request.
	request func(t *testing.T) context.Context
	// limit returns a context whose deadline passes after the duration:
	// in real time for the engine, on its clock for the model.
	limit func(t *testing.T, d time.Duration) context.Context
	// interrupted sends a request over a connection that is lost while
	// the request is in progress. It returns the error of the request and
	// the engine as a new connection reaches it.
	interrupted func(t *testing.T, request func(ctx context.Context, e engine.Engine) error) (engine.Engine, error)
}

// tagged returns the reference of an image of the registry by a tag, and
// pinned its reference by the digest of that tag.
func (w *world) tagged(tag string) string { return w.registry + "/" + repository + ":" + tag }

func (w *world) pinned(tag string) string {
	return w.registry + "/" + repository + "@" + w.digests[tag]
}

// situation is one situation of the table: requests and the answers that
// both engines must give.
type situation struct {
	name string
	run  func(s *scene)
}

// scene is one situation in progress: its test, and the engine that it
// is run against.
type scene struct {
	*testing.T
	world *world
}

// TestContract sends the same requests to the Docker Engine of a test
// server, through the client of this package and sessions of a shared
// connection, and to the model server, and holds both against the same
// expectation: the normal answer of every request, and every error answer
// that a fact of docs/design/assumptions.md states and that a test can
// provoke.
//
// Spec: HST-032, HST-033, HST-038, HST-041, IMG-007, IMG-008, IMG-031, IMG-042, NET-001, SCT-016, SCT-022
func TestContract(t *testing.T) {
	var mu sync.Mutex
	var servers []string
	nothingLeft(t, func() []string { return servers })
	for _, version := range []string{testserver.EngineMinimum, testserver.EngineNewest} {
		t.Run(version, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			server := testserver.Start(ctx, t, version)
			began := time.Now()
			registry := testserver.StartRegistry(ctx, t, server)
			t.Logf("the registry started in %s", time.Since(began).Round(time.Millisecond))
			mu.Lock()
			servers = append(servers, server.Name(), registry.Name())
			mu.Unlock()
			worlds := []*world{realWorld(t, server, registry, version), modelWorld(t, version)}
			for _, w := range worlds {
				t.Run(w.name, func(t *testing.T) {
					for _, s := range situations() {
						t.Run(s.name, func(t *testing.T) { s.run(&scene{T: t, world: w}) })
					}
					if w.client != nil {
						t.Run("engine_only", func(t *testing.T) { engineOnly(&scene{T: t, world: w}) })
					}
					leftovers(t, w)
				})
			}
		})
	}
}

// realWorld returns the engine of a test server, reached through the
// client over a shared connection, with the images of the situations in
// the engine and in the registry.
func realWorld(t *testing.T, server *testserver.Server, registry *testserver.Registry, version string) *world {
	t.Helper()
	s := newSite(t, server)
	connection := s.connect(t.Context())
	run(t.Context(), t, connection, imagesScript)
	began := time.Now()
	digests := map[string]string{}
	for tag, changes := range instructions() {
		digests[tag] = registry.Publish(t.Context(), t, repository, tag, changes...)
	}
	digests[tagIndex] = registry.PublishIndex(t.Context(), t, repository, tagIndex, tagPlain)
	t.Logf("the registry holds %d images after %s", len(digests), time.Since(began).Round(time.Millisecond))
	e := newEngine(t, connection)
	deadline := func(t *testing.T, d time.Duration) context.Context {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), d)
		t.Cleanup(cancel)
		return ctx
	}
	return &world{
		name:     "engine",
		version:  version,
		engine:   e,
		client:   e,
		server:   server,
		host:     server.Name(),
		registry: registry.Address,
		digests:  digests,
		request: func(t *testing.T) context.Context {
			t.Helper()
			return deadline(t, requestTimeout)
		},
		limit: deadline,
		interrupted: func(t *testing.T, request func(ctx context.Context, e engine.Engine) error) (engine.Engine, error) {
			t.Helper()
			// A site of its own, so that the connection of the other
			// situations stays.
			other := newSite(t, server)
			first := newEngine(t, other.connect(t.Context()))
			// The API version is settled, so that the request itself is
			// in progress when the connection is cut.
			if _, err := first.Info(deadline(t, requestTimeout)); err != nil {
				t.Fatalf("Info before the cut: got %v, want the engine", err)
			}
			done := make(chan error, 1)
			go func() { done <- request(deadline(t, 2*time.Minute), first) }()
			time.Sleep(1500 * time.Millisecond)
			other.relay.cut()
			err := <-done
			var lost *transport.ConnectionLostError
			if !errors.As(err, &lost) {
				t.Errorf("request over a connection that was cut: got %v, want an error that wraps a *transport.ConnectionLostError", err)
			}
			return newEngine(t, other.connect(t.Context())), err
		},
	}
}

// newEngine returns the engine of a connection. It is closed with the
// test, and the test fails when it still holds a stream then.
func newEngine(t *testing.T, connection *transport.Connection) *stream.Engine {
	t.Helper()
	e, err := stream.New(stream.Over(connection))
	if err != nil {
		t.Fatalf("stream.New: got %v, want an engine", err)
	}
	t.Cleanup(func() {
		if err := e.Close(); err != nil {
			t.Errorf("Close of the engine: got %v, want no error", err)
		}
	})
	return e
}

// modelWorld returns a model server with the images of the situations.
func modelWorld(t *testing.T, version string) *world {
	t.Helper()
	clock := model.NewClock()
	s := model.New(t, clock, model.Options{Version: version})
	modelImages(s)
	// The model reports the host name of the machine of the test.
	host, err := os.Hostname()
	if err != nil {
		t.Fatalf("host name of the machine: got %v, want a name", err)
	}
	return &world{
		name:     "model",
		version:  version,
		engine:   s,
		host:     host,
		registry: modelRegistry,
		digests:  modelRegistryImages(s),
		request: func(t *testing.T) context.Context {
			t.Helper()
			return t.Context()
		},
		limit: func(t *testing.T, d time.Duration) context.Context {
			t.Helper()
			ctx, cancel := clock.WithTimeout(t.Context(), d)
			t.Cleanup(cancel)
			return ctx
		},
		interrupted: func(t *testing.T, request func(ctx context.Context, e engine.Engine) error) (engine.Engine, error) {
			t.Helper()
			// The connection is lost after the request arrived, before
			// its answer.
			injector := fault.NewInjector(fault.Interruption{Kind: fault.LostAfter, At: 1})
			return s, request(t.Context(), injector.Engine(serverName, s))
		},
	}
}

// writerFunc is a function as a writer.
type writerFunc func(p []byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

// answer names the kind of an error in words, with what tells the cases
// of one kind apart.
func answer(err error) string {
	var (
		notFound *engine.NotFoundError
		noImage  *engine.NoSuchImageError
		conflict *engine.ConflictError
		response *engine.ResponseError
		noAnswer *engine.NoAnswerError
	)
	switch {
	case err == nil:
		return "no error"
	case errors.As(err, &notFound):
		return "NotFoundError, " + string(notFound.Kind)
	case errors.As(err, &noImage):
		return "NoSuchImageError"
	case errors.As(err, &conflict):
		return "ConflictError, " + conflict.Reason.String()
	case errors.As(err, &response):
		return "ResponseError, status " + strconv.Itoa(response.Status)
	case errors.As(err, &noAnswer):
		return "NoAnswerError"
	default:
		return fmt.Sprintf("another error, %T", err)
	}
}

// The answers that the situations expect.
const (
	ok               = "no error"
	noContainer      = "NotFoundError, container"
	noExec           = "NotFoundError, exec"
	noNetwork        = "NotFoundError, network"
	noVolume         = "NotFoundError, volume"
	noImage          = "NoSuchImageError"
	nameInUse        = "ConflictError, the name is in use"
	removalRunning   = "ConflictError, a removal is already in progress"
	notRunning       = "ConflictError, the container does not run"
	running          = "ConflictError, the container runs"
	inUse            = "ConflictError, the object is in use"
	badRequest       = "ResponseError, status 400"
	forbidden        = "ResponseError, status 403"
	notFoundResponse = "ResponseError, status 404"
	serverError      = "ResponseError, status 500"
	notReadable      = "ResponseError, status 501"
	noAnswer         = "NoAnswerError"
)

// want fails the test when the answer of a request is not the expected
// one.
func want(t *testing.T, request string, err error, expected string) {
	t.Helper()
	if got := answer(err); got != expected {
		t.Errorf("%s: got %s (%v), want %s", request, got, err, expected)
	}
}

// refusal ends the message of the engine for a registry that refuses the
// connection (F-952, F-953).
const refusal = "connect: connection refused"

// wantMessage fails the test when the error of a request is a
// ResponseError whose message does not begin and end as expected. Another
// error is the subject of want.
func wantMessage(t *testing.T, request string, err error, begins, ends string) {
	t.Helper()
	var response *engine.ResponseError
	if errors.As(err, &response) && (!strings.HasPrefix(response.Message, begins) || !strings.HasSuffix(response.Message, ends)) {
		t.Errorf("%s: got the message %q, want one that begins with %q and ends with %q", request, response.Message, begins, ends)
	}
}

// create creates a container that carries the label of the situations,
// and removes it with its anonymous volumes when the test ends.
func (w *world) create(t *testing.T, spec engine.ContainerSpec) string {
	t.Helper()
	if spec.Labels == nil {
		spec.Labels = map[string]string{}
	}
	spec.Labels[label] = t.Name()
	id, err := w.engine.ContainerCreate(w.request(t), spec)
	if err != nil {
		t.Fatalf("ContainerCreate(%s): got %v, want a container", spec.Name, err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), requestTimeout)
		defer cancel()
		err := w.engine.ContainerRemove(ctx, id, engine.RemoveOptions{Force: true, Volumes: true})
		if got := answer(err); got != ok && got != noContainer {
			t.Errorf("removal of the container %s after the test: got %v, want it removed", spec.Name, err)
		}
	})
	return id
}

// start creates and starts a container.
func (w *world) start(t *testing.T, spec engine.ContainerSpec) string {
	t.Helper()
	id := w.create(t, spec)
	if err := w.engine.ContainerStart(w.request(t), id); err != nil {
		t.Fatalf("ContainerStart(%s): got %v, want no error", spec.Name, err)
	}
	return id
}

// inspect returns a container that must exist.
func (w *world) inspect(t *testing.T, id string) engine.Container {
	t.Helper()
	c, err := w.engine.ContainerInspect(w.request(t), id)
	if err != nil {
		t.Fatalf("ContainerInspect: got %v, want the container", err)
	}
	return c
}

// network creates a network and removes it when the test ends.
func (w *world) network(t *testing.T, spec engine.NetworkSpec) string {
	t.Helper()
	id, err := w.engine.NetworkCreate(w.request(t), spec)
	if err != nil {
		t.Fatalf("NetworkCreate(%s): got %v, want a network", spec.Name, err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), requestTimeout)
		defer cancel()
		if got := answer(w.engine.NetworkRemove(ctx, id)); got != ok && got != noNetwork {
			t.Errorf("removal of the network %s after the test: got %s, want it removed", spec.Name, got)
		}
	})
	return id
}

// volume creates a volume and removes it when the test ends.
func (w *world) volume(t *testing.T, spec engine.VolumeSpec) engine.Volume {
	t.Helper()
	v, err := w.engine.VolumeCreate(w.request(t), spec)
	if err != nil {
		t.Fatalf("VolumeCreate(%s): got %v, want a volume", spec.Name, err)
	}
	w.dropVolume(t, spec.Name)
	return v
}

// dropVolume removes a volume when the test ends.
func (w *world) dropVolume(t *testing.T, name string) {
	t.Helper()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), requestTimeout)
		defer cancel()
		if got := answer(w.engine.VolumeRemove(ctx, name)); got != ok && got != noVolume {
			t.Errorf("removal of the volume %s after the test: got %s, want it removed", name, got)
		}
	})
}

// leftovers fails the test when a situation left a container, a network
// of its own or a volume behind.
func leftovers(t *testing.T, w *world) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), requestTimeout)
	defer cancel()
	containers, err := w.engine.ContainerList(ctx, nil)
	if err != nil || len(containers) != 0 {
		t.Errorf("containers after the situations: got %+v and %v, want none", containers, err)
	}
	volumes, err := w.engine.VolumeList(ctx, nil)
	if err != nil || len(volumes) != 0 {
		t.Errorf("volumes after the situations: got %+v and %v, want none", volumes, err)
	}
	networks, err := w.engine.NetworkList(ctx, map[string]string{label: "yes"})
	if err != nil || len(networks) != 0 {
		t.Errorf("networks after the situations: got %+v and %v, want none", networks, err)
	}
}

// archive returns a tar archive with one file.
func archive(t *testing.T, name string) *bytes.Buffer {
	t.Helper()
	const content = "content of a file of the contract tests\n"
	var buffer bytes.Buffer
	w := tar.NewWriter(&buffer)
	if err := w.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(content))}); err != nil {
		t.Fatalf("write the header of the archive: %v", err)
	}
	if _, err := w.Write([]byte(content)); err != nil {
		t.Fatalf("write the archive: %v", err)
	}
	if err := w.Close(); err != nil {
		t.Fatalf("close the archive: %v", err)
	}
	return &buffer
}

// docker runs one command of the docker program of the machine and
// returns its standard output. No shell is involved.
func docker(ctx context.Context, arguments ...string) (string, error) {
	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, "docker", arguments...) //nolint:gosec // The program has a fixed name, and the arguments are constants and names of test servers.
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	cmd.WaitDelay = 5 * time.Second
	if err := cmd.Run(); err != nil {
		return "", errors.Join(err, errors.New(strings.TrimSpace(stderr.String())))
	}
	return stdout.String(), nil
}

// situations returns the table of the contract tests. Each situation
// creates what it needs under names of its own and removes it.
func situations() []situation {
	return []situation{
		{"info", func(s *scene) {
			t, w := s.T, s.world
			// F-112, F-580.
			info, err := w.engine.Info(w.request(t))
			want(t, "Info", err, ok)
			if info.ID == "" || info.Version != w.version || !info.ContainerdImageStore {
				t.Errorf("Info: got %+v, want an identifier, the version %s and the containerd image store", info, w.version)
			}
			again, err := w.engine.Info(w.request(t))
			if err != nil || again.ID != info.ID {
				t.Errorf("Info a second time: got %+v and %v, want the same identifier", again, err)
			}
			// What the checks of a server read (HST-032, HST-033): the
			// host name and the kernel release of the server, which a test
			// server shares with the machine, the version of the control
			// groups and the state of the swarm.
			kernel, err := os.ReadFile(kernelFile)
			if err != nil {
				t.Fatalf("kernel release of the machine: got %v, want it", err)
			}
			if info.Name != w.host || info.Kernel != strings.TrimSpace(string(kernel)) || info.CgroupVersion != "2" || info.Swarm != engine.SwarmInactive {
				t.Errorf("Info: got the host name %q, the kernel release %q, control groups version %q and the swarm state %q, want %q, %q, \"2\" and %q",
					info.Name, info.Kernel, info.CgroupVersion, info.Swarm, w.host, strings.TrimSpace(string(kernel)), engine.SwarmInactive)
			}
			// F-950: the built-in seccomp profile, and neither rootless mode
			// nor user namespace remapping.
			if !slices.Contains(info.SecurityOptions, engine.SecuritySeccompBuiltin) ||
				info.HasSecurityFeature(engine.SecurityRootless) || info.HasSecurityFeature(engine.SecurityUserNamespace) {
				t.Errorf("Info: got the security options %q, want %q among them and neither %q nor %q",
					info.SecurityOptions, engine.SecuritySeccompBuiltin, engine.SecurityRootless, engine.SecurityUserNamespace)
			}
			// F-951: a daemon whose settings name no insecure registry
			// lists the loopback ranges.
			if expected := []string{"127.0.0.0/8", "::1/128"}; !slices.Equal(info.InsecureRegistries, expected) {
				t.Errorf("Info: got the insecure registries %q, want the loopback ranges %q", info.InsecureRegistries, expected)
			}
			// F-960: a Docker Engine names itself: its product, and the
			// component "Engine" as the first of its components.
			if info.Platform != "Docker Engine - Community" || len(info.Components) == 0 || info.Components[0] != engine.ComponentEngine {
				t.Errorf("Info: got the platform %q and the components %q, want the platform of the packages of Docker and the component %q first",
					info.Platform, info.Components, engine.ComponentEngine)
			}
			// F-961: the platform, the resources and the settings of the
			// daemon.
			if info.OSType != "linux" || info.OperatingSystem == "" || (info.Architecture != "x86_64" && info.Architecture != "aarch64") {
				t.Errorf("Info: got the operating system %q of the kind %q on %q, want a Linux system on x86_64 or aarch64", info.OperatingSystem, info.OSType, info.Architecture)
			}
			if info.CPUs < 1 || info.Memory < 1 || info.DataRoot != "/var/lib/docker" {
				t.Errorf("Info: got %d processors, %d bytes of memory and the data directory %q, want both numbers and /var/lib/docker", info.CPUs, info.Memory, info.DataRoot)
			}
			if (info.CgroupDriver != "systemd" && info.CgroupDriver != "cgroupfs") || info.StorageDriver != "overlayfs" || info.LoggingDriver != "json-file" ||
				info.LiveRestore || (info.FirewallBackend != "iptables" && info.FirewallBackend != "nftables") {
				t.Errorf("Info: got the control group driver %q, the storage driver %q, the logging driver %q, live restore %t and the firewall backend %q, want the settings of a daemon with its defaults",
					info.CgroupDriver, info.StorageDriver, info.LoggingDriver, info.LiveRestore, info.FirewallBackend)
			}
			t.Logf("Info: %+v", info)
		}},
		{"container_with_every_property", func(s *scene) {
			t, w := s.T, s.world
			network := w.network(t, engine.NetworkSpec{Name: "contract-properties", Labels: map[string]string{label: "yes"}})
			spec := engine.ContainerSpec{
				Name:          "contract-properties",
				Image:         runImage,
				Entrypoint:    []string{sleep},
				Command:       []string{"600"},
				WorkingDir:    "/usr",
				Environment:   []engine.Variable{{Name: "CONTRACT", Value: "a value = with signs"}},
				User:          "1000:1000",
				Hostname:      "properties",
				Labels:        map[string]string{"dev.starshift.service": "web"},
				Init:          true,
				HealthCheck:   engine.HealthCheck{Command: []string{sleep, "0"}, Interval: time.Minute, Timeout: 5 * time.Second, Retries: 2, StartPeriod: time.Second},
				RestartPolicy: engine.RestartUnlessStopped,
				StopSignal:    "SIGINT",
				StopTimeout:   3 * time.Second,
				Resources:     engine.Resources{Memory: 64 << 20, NanoCPUs: 500_000_000, PidsLimit: 32},
				Security:      engine.Security{NoNewPrivileges: true, CapDrop: []string{"ALL"}, CapAdd: []string{"NET_BIND_SERVICE"}, ReadOnly: true, Sysctls: map[string]string{"net.ipv4.ip_unprivileged_port_start": "0"}},
				Logging:       engine.Logging{Driver: "local", Options: map[string]string{"max-size": "1m"}},
				Networks:      []engine.Attachment{{Network: "contract-properties", Aliases: []string{"web"}}},
				Mounts:        []engine.Mount{{Type: engine.MountTmpfs, Target: "/scratch", Size: 1 << 20}},
				Ports:         []engine.Port{{HostIP: "127.0.0.1", HostPort: 18080, ContainerPort: 80, Protocol: "tcp"}},
			}
			id := w.create(t, spec)
			created := w.inspect(t, id)
			// Nothing starts a container but ContainerStart (F-085), and
			// the identifier of its network is stated once it was started
			// (F-790).
			if created.State != engine.StateCreated || !created.StartedAt.IsZero() || !created.FinishedAt.IsZero() {
				t.Errorf("container before its start: got the state %q and the start time %s, want %q and none", created.State, created.StartedAt, engine.StateCreated)
			}
			if len(created.Networks) != 1 || created.Networks[0].Network != "contract-properties" || created.Networks[0].NetworkID != "" {
				t.Errorf("networks before the start: got %+v, want the network by its name and without its identifier", created.Networks)
			}
			want(t, "ContainerStart", w.engine.ContainerStart(w.request(t), id), ok)
			got := w.inspect(t, id)
			fields := map[string][2]any{
				"ID":              {got.ID, id},
				"Name":            {got.Name, spec.Name},
				"Image":           {got.Image, spec.Image},
				"State":           {got.State, engine.StateRunning},
				"Label":           {got.Labels["dev.starshift.service"], "web"},
				"Entrypoint":      {strings.Join(got.Entrypoint, "|"), strings.Join(spec.Entrypoint, "|")},
				"Command":         {strings.Join(got.Command, "|"), strings.Join(spec.Command, "|")},
				"WorkingDir":      {got.WorkingDir, spec.WorkingDir},
				"User":            {got.User, spec.User},
				"Hostname":        {got.Hostname, spec.Hostname},
				"Init":            {got.Init, true},
				"Health command":  {strings.Join(got.HealthCheck.Command, "|"), strings.Join(spec.HealthCheck.Command, "|")},
				"Health shell":    {got.HealthCheck.Shell, false},
				"Health interval": {got.HealthCheck.Interval, spec.HealthCheck.Interval},
				"Health timeout":  {got.HealthCheck.Timeout, spec.HealthCheck.Timeout},
				"Health retries":  {got.HealthCheck.Retries, spec.HealthCheck.Retries},
				"Health start":    {got.HealthCheck.StartPeriod, spec.HealthCheck.StartPeriod},
				"RestartPolicy":   {got.RestartPolicy, spec.RestartPolicy},
				"StopSignal":      {got.StopSignal, spec.StopSignal},
				"StopTimeout":     {got.StopTimeout, spec.StopTimeout},
				"Resources":       {got.Resources, spec.Resources},
				"NoNewPrivileges": {got.Security.NoNewPrivileges, true},
				"CapDrop":         {strings.Join(got.Security.CapDrop, "|"), "ALL"},
				"CapAdd":          {strings.Join(got.Security.CapAdd, "|"), "NET_BIND_SERVICE"},
				"ReadOnly":        {got.Security.ReadOnly, true},
				"Privileged":      {got.Security.Privileged, false},
				"Sysctl":          {got.Security.Sysctls["net.ipv4.ip_unprivileged_port_start"], "0"},
				"Logging driver":  {got.Logging.Driver, "local"},
				"Logging option":  {got.Logging.Options["max-size"], "1m"},
			}
			for field, pair := range fields {
				if pair[0] != pair[1] {
					t.Errorf("inspected container, %s: got %v, want %v", field, pair[0], pair[1])
				}
			}
			if got.StartedAt.IsZero() {
				t.Errorf("inspected container: got no start time, want one")
			}
			// The values are stored in the configuration of the container
			// and returned by an inspection (F-147).
			if !slices.Contains(got.Environment, spec.Environment[0]) {
				t.Errorf("inspected container, environment: got %+v, want %+v among them", got.Environment, spec.Environment[0])
			}
			if len(got.Mounts) != 1 || got.Mounts[0] != spec.Mounts[0] {
				t.Errorf("inspected container, mounts: got %+v, want %+v", got.Mounts, spec.Mounts)
			}
			if len(got.Ports) != 1 || got.Ports[0] != spec.Ports[0] {
				t.Errorf("inspected container, ports: got %+v, want %+v", got.Ports, spec.Ports)
			}
			if len(got.Networks) != 1 || got.Networks[0].Network != "contract-properties" || got.Networks[0].NetworkID != network ||
				!slices.Contains(got.Networks[0].Aliases, "web") {
				t.Errorf("inspected container, networks: got %+v, want the network with its identifier %s and the alias", got.Networks, network)
			}
		}},
		{"container_that_does_not_exist", func(s *scene) {
			t, w := s.T, s.world
			// F-740 to F-745, F-656, F-672, F-534, F-659.
			e := w.engine
			_, err := e.ContainerInspect(w.request(t), missingID)
			want(t, "ContainerInspect", err, noContainer)
			var notFound *engine.NotFoundError
			if errors.As(err, &notFound) && notFound.ID != missingID {
				t.Errorf("ContainerInspect: got the identifier %q in the error, want %q", notFound.ID, missingID)
			}
			want(t, "ContainerStart", e.ContainerStart(w.request(t), missingID), noContainer)
			want(t, "ContainerKill", e.ContainerKill(w.request(t), missingID, engine.SignalTerminate), noContainer)
			want(t, "ContainerUpdate", e.ContainerUpdate(w.request(t), missingID, engine.RestartNo), noContainer)
			_, err = e.ContainerWait(w.request(t), missingID)
			want(t, "ContainerWait", err, noContainer)
			want(t, "ContainerRemove", e.ContainerRemove(w.request(t), missingID, engine.RemoveOptions{}), noContainer)
			want(t, "ContainerRemove with force", e.ContainerRemove(w.request(t), missingID, engine.RemoveOptions{Force: true}), noContainer)
			_, err = e.ContainerLogs(w.request(t), missingID, 10)
			want(t, "ContainerLogs", err, noContainer)
			_, err = e.ContainerMemory(w.request(t), missingID)
			want(t, "ContainerMemory", err, noContainer)
			_, err = e.ContainerStatPath(w.request(t), missingID, "/usr/bin")
			want(t, "ContainerStatPath", err, noContainer)
			want(t, "ContainerUpload", e.ContainerUpload(w.request(t), missingID, "/usr/bin", archive(t, "file")), noContainer)
			_, _, err = e.ContainerReadFile(w.request(t), missingID, "/usr/bin/sleep", 16)
			want(t, "ContainerReadFile", err, noContainer)
			_, err = e.ExecCreate(w.request(t), missingID, engine.ExecSpec{Command: sleeping()})
			want(t, "ExecCreate", err, noContainer)
			_, err = e.ContainerInspect(w.request(t), "")
			want(t, "ContainerInspect without an identifier", err, noContainer)
		}},
		{"creation_that_is_refused", func(s *scene) {
			t, w := s.T, s.world
			e := w.engine
			w.create(t, engine.ContainerSpec{Name: "contract-taken", Image: runImage, Command: sleeping()})
			// F-116.
			_, err := e.ContainerCreate(w.request(t), engine.ContainerSpec{Name: "contract-taken", Image: runImage, Command: sleeping()})
			want(t, "ContainerCreate with a name in use", err, nameInUse)
			// F-547.
			_, err = e.ContainerCreate(w.request(t), engine.ContainerSpec{Name: "contract-no-image", Image: "contract-missing:1", Command: sleeping()})
			want(t, "ContainerCreate with an image that the server does not hold", err, noImage)
			var missing *engine.NoSuchImageError
			if errors.As(err, &missing) && missing.Reference != "contract-missing:1" {
				t.Errorf("ContainerCreate: got the reference %q in the error, want %q", missing.Reference, "contract-missing:1")
			}
			// F-718, F-722, F-793.
			_, err = e.ContainerCreate(w.request(t), engine.ContainerSpec{Name: "-contract", Image: runImage, Command: sleeping()})
			want(t, "ContainerCreate with a name that breaks the pattern", err, badRequest)
			_, err = e.ContainerCreate(w.request(t), engine.ContainerSpec{Name: "contract-host", Image: runImage, Command: sleeping(), Hostname: strings.Repeat("h", 65)})
			want(t, "ContainerCreate with a host name of 65 bytes", err, badRequest)
			containers, err := e.ContainerList(w.request(t), map[string]string{label: t.Name()})
			if err != nil || len(containers) != 1 {
				t.Errorf("containers after the refused creations: got %+v and %v, want the one container", containers, err)
			}
		}},
		{"creation_with_a_network_that_does_not_exist", func(s *scene) {
			t, w := s.T, s.world
			// F-780.
			id := w.create(t, engine.ContainerSpec{Name: "contract-no-network", Image: runImage, Command: sleeping(), Networks: []engine.Attachment{{Network: "contract-absent"}}})
			err := w.engine.ContainerStart(w.request(t), id)
			want(t, "ContainerStart with a network that does not exist", err, notFoundResponse)
			if c := w.inspect(t, id); c.State != engine.StateCreated || len(c.Networks) != 1 || c.Networks[0].Network != "contract-absent" {
				t.Errorf("container after the failed start: got the state %q and the networks %+v, want %q and the entry of the network", c.State, c.Networks, engine.StateCreated)
			}
		}},
		{"creation_with_a_volume_that_does_not_exist", func(s *scene) {
			t, w := s.T, s.world
			// F-794.
			w.dropVolume(t, "contract-made")
			id := w.create(t, engine.ContainerSpec{Name: "contract-volume-made", Image: runImage, Command: sleeping(), Mounts: []engine.Mount{{Type: engine.MountVolume, Source: "contract-made", Target: "/made"}}})
			v, err := w.engine.VolumeInspect(w.request(t), "contract-made")
			if err != nil || v.Name != "contract-made" || len(v.Labels) != 0 {
				t.Errorf("volume that the creation made: got %+v and %v, want the volume without labels", v, err)
			}
			if c := w.inspect(t, id); len(c.Mounts) != 1 || c.Mounts[0] != (engine.Mount{Type: engine.MountVolume, Source: "contract-made", Target: "/made"}) {
				t.Errorf("mounts of the container: got %+v, want the volume at /made", c.Mounts)
			}
			// F-654: a volume with a name is never removed with its
			// container.
			want(t, "ContainerRemove with its volumes", w.engine.ContainerRemove(w.request(t), id, engine.RemoveOptions{Volumes: true}), ok)
			if _, err := w.engine.VolumeInspect(w.request(t), "contract-made"); err != nil {
				t.Errorf("volume after the removal of its container: got %v, want the volume", err)
			}
		}},
		{"start", func(s *scene) {
			t, w := s.T, s.world
			e := w.engine
			id := w.start(t, engine.ContainerSpec{Name: "contract-start", Image: runImage, Command: sleeping(), Init: true})
			// F-792.
			want(t, "ContainerStart of a container that runs", e.ContainerStart(w.request(t), id), ok)
			if c := w.inspect(t, id); c.State != engine.StateRunning {
				t.Errorf("state after the second start: got %q, want %q", c.State, engine.StateRunning)
			}
			ended := w.start(t, engine.ContainerSpec{Name: "contract-start-again", Image: runImage, Command: exiting()})
			status, err := e.ContainerWait(w.limit(t, requestTimeout), ended)
			if err != nil || status != 7 {
				t.Fatalf("ContainerWait: got the status %d and %v, want 7", status, err)
			}
			want(t, "ContainerStart of a container that has exited", e.ContainerStart(w.request(t), ended), ok)
			status, err = e.ContainerWait(w.limit(t, requestTimeout), ended)
			if err != nil || status != 7 {
				t.Errorf("ContainerWait after the second start: got the status %d and %v, want 7", status, err)
			}
			logs, err := e.ContainerLogs(w.request(t), ended, 10)
			if err != nil || strings.Count(string(logs), "\n") != 4 {
				t.Errorf("log after two starts: got %q and %v, want the two lines of each start", logs, err)
			}
		}},
		{"memory_of_a_container", func(s *scene) {
			t, w := s.T, s.world
			// F-2910.
			id := w.start(t, engine.ContainerSpec{Name: "contract-memory", Image: runImage, Command: sleeping()})
			used, err := w.engine.ContainerMemory(w.request(t), id)
			if err != nil || used <= 0 || used > 64<<20 {
				t.Errorf("ContainerMemory of a container that sleeps: got %d bytes and %v, want more than 0 and at most 64 MiB", used, err)
			}
			want(t, "ContainerKill", w.engine.ContainerKill(w.request(t), id, engine.SignalKill), ok)
			if _, err := w.engine.ContainerWait(w.request(t), id); err != nil {
				t.Errorf("ContainerWait: got %v, want no error", err)
			}
			if used, err = w.engine.ContainerMemory(w.request(t), id); err != nil || used != 0 {
				t.Errorf("ContainerMemory of a container that has ended: got %d bytes and %v, want 0", used, err)
			}
		}},
		{"start_with_a_port_in_use", func(s *scene) {
			t, w := s.T, s.world
			// F-552, F-558, F-781.
			port := []engine.Port{{HostIP: "127.0.0.1", HostPort: 18081, ContainerPort: 80, Protocol: "tcp"}}
			w.start(t, engine.ContainerSpec{Name: "contract-port-a", Image: runImage, Command: sleeping(), Ports: port})
			second := w.create(t, engine.ContainerSpec{Name: "contract-port-b", Image: runImage, Command: sleeping(), Ports: port})
			want(t, "ContainerStart with a port in use", w.engine.ContainerStart(w.request(t), second), serverError)
			if c := w.inspect(t, second); c.State != engine.StateCreated {
				t.Errorf("state after the failed start: got %q, want %q", c.State, engine.StateCreated)
			}
		}},
		{"wait_logs_and_state_of_a_container_that_ends", func(s *scene) {
			t, w := s.T, s.world
			e := w.engine
			id := w.create(t, engine.ContainerSpec{Name: "contract-ends", Image: runImage, Command: exiting()})
			// F-530.
			status, err := e.ContainerWait(w.limit(t, requestTimeout), id)
			if err != nil || status != 0 {
				t.Errorf("ContainerWait before the start: got the status %d and %v, want 0 at once", status, err)
			}
			want(t, "ContainerStart", e.ContainerStart(w.request(t), id), ok)
			status, err = e.ContainerWait(w.limit(t, requestTimeout), id)
			if err != nil || status != 7 {
				t.Errorf("ContainerWait: got the status %d and %v, want 7", status, err)
			}
			// F-121.
			if c := w.inspect(t, id); c.State != engine.StateExited || c.ExitCode != 7 || c.StartedAt.IsZero() || c.FinishedAt.Before(c.StartedAt) {
				t.Errorf("container after its end: got the state %q, the exit status %d and the start time %s, want %q, 7 and a start time", c.State, c.ExitCode, c.StartedAt, engine.StateExited)
			}
			// F-673. The two output streams reach the log in either order.
			logs, err := e.ContainerLogs(w.request(t), id, 10)
			want(t, "ContainerLogs", err, ok)
			lines := strings.Split(strings.TrimSuffix(string(logs), "\n"), "\n")
			var texts []string
			for _, line := range lines {
				stamp, text, _ := strings.Cut(line, " ")
				if _, err := time.Parse(time.RFC3339Nano, stamp); err != nil {
					t.Errorf("log line %q: got no timestamp of the engine at its beginning: %v", line, err)
				}
				texts = append(texts, text)
			}
			slices.Sort(texts)
			if !slices.Equal(texts, []string{"err", "out"}) {
				t.Errorf("log: got %q, want one line of each output stream", logs)
			}
			last, err := e.ContainerLogs(w.request(t), id, 1)
			if err != nil || strings.Count(string(last), "\n") != 1 {
				t.Errorf("last line of the log: got %q and %v, want one line", last, err)
			}
			// F-672.
			want(t, "ContainerKill of a container that has exited", e.ContainerKill(w.request(t), id, engine.SignalTerminate), notRunning)
			// F-659.
			_, err = e.ExecCreate(w.request(t), id, engine.ExecSpec{Command: sleeping()})
			want(t, "ExecCreate in a container that has exited", err, notRunning)
		}},
		{"log_that_cannot_be_read", func(s *scene) {
			t, w := s.T, s.world
			// F-674.
			id := w.start(t, engine.ContainerSpec{Name: "contract-no-log", Image: runImage, Command: sleeping(), Logging: engine.Logging{Driver: "none"}})
			_, err := w.engine.ContainerLogs(w.request(t), id, 10)
			want(t, "ContainerLogs with the driver none", err, notReadable)
			want(t, "ContainerFollow with the driver none", w.engine.ContainerFollow(w.request(t), id, engine.Streams{}), notReadable)
			want(t, "ContainerTail with the driver none", w.engine.ContainerTail(w.request(t), id, engine.LogSelection{Tail: 1}, engine.Streams{}), notReadable)
		}},
		{"selected_part_of_a_log", func(s *scene) {
			t, w := s.T, s.world
			e := w.engine
			id := w.start(t, engine.ContainerSpec{Name: "contract-selected", Image: runImage, Command: exiting()})
			if _, err := e.ContainerWait(w.limit(t, requestTimeout), id); err != nil {
				t.Fatalf("ContainerWait: got %v, want the end of the container", err)
			}
			// F-1030 and F-1031: an inspection states the time of the
			// creation and the number of restarts, and a listing the time
			// of the creation in whole seconds.
			inspected := w.inspect(t, id)
			if inspected.Created.IsZero() || inspected.Created.After(inspected.StartedAt) || inspected.RestartCount != 0 {
				t.Errorf("container that ended: got the creation time %s, the start time %s and the restart count %d, want a creation before the start and no restart", inspected.Created, inspected.StartedAt, inspected.RestartCount)
			}
			listed, err := e.ContainerList(w.request(t), nil)
			want(t, "ContainerList", err, ok)
			for _, summary := range listed {
				if summary.ID == id && !summary.Created.Equal(inspected.Created.Truncate(time.Second)) {
					t.Errorf("listed container: got the creation time %s, want %s", summary.Created, inspected.Created.Truncate(time.Second))
				}
			}
			// selected returns the texts of the lines that a selection
			// copies, in ascending order: the two output streams reach the
			// log in either order. Every line begins with the timestamp of
			// the engine (F-1032).
			selected := func(request string, selection engine.LogSelection) []string {
				var stdout, stderr strings.Builder
				want(t, request, e.ContainerTail(w.limit(t, requestTimeout), id, selection, engine.Streams{Stdout: &stdout, Stderr: &stderr}), ok)
				var texts []string
				for line := range strings.Lines(stdout.String() + stderr.String()) {
					stamp, text, _ := strings.Cut(strings.TrimSuffix(line, "\n"), " ")
					if _, err := time.Parse(time.RFC3339Nano, stamp); err != nil {
						t.Errorf("%s: line %q: got no timestamp of the engine at its beginning: %v", request, line, err)
					}
					texts = append(texts, text)
				}
				slices.Sort(texts)
				return texts
			}
			both := []string{"err", "out"}
			before, after := inspected.Created.Add(-time.Minute), inspected.FinishedAt.Add(time.Minute)
			for _, test := range []struct {
				request   string
				selection engine.LogSelection
				lines     int
			}{
				// F-673: the log of a container that has stopped is copied.
				{"ContainerTail of every line", engine.LogSelection{Tail: engine.AllLines}, 2},
				{"ContainerTail of the last line", engine.LogSelection{Tail: 1}, 1},
				{"ContainerTail of no line", engine.LogSelection{Tail: 0}, 0},
				// F-1033.
				{"ContainerTail since a time before the log", engine.LogSelection{Tail: engine.AllLines, Since: before}, 2},
				{"ContainerTail since a time after the log", engine.LogSelection{Tail: engine.AllLines, Since: after}, 0},
				{"ContainerTail until a time after the log", engine.LogSelection{Tail: engine.AllLines, Until: after}, 2},
				{"ContainerTail until a time before the log", engine.LogSelection{Tail: engine.AllLines, Until: before}, 0},
				// F-985 and F-673: the followed log of a container that has
				// stopped ends.
				{"ContainerTail that follows a container that has exited", engine.LogSelection{Tail: engine.AllLines, Follow: true}, 2},
			} {
				got := selected(test.request, test.selection)
				if len(got) != test.lines || (test.lines == 2 && !slices.Equal(got, both)) {
					t.Errorf("%s: got %q, want %d of the lines %q", test.request, got, test.lines, both)
				}
			}
			// F-743.
			want(t, "ContainerTail of a container that does not exist", e.ContainerTail(w.request(t), missingID, engine.LogSelection{Tail: 1}, engine.Streams{}), noContainer)
		}},
		{"selected_log_whose_deadline_passes", func(s *scene) {
			t, w := s.T, s.world
			// F-986.
			id := w.start(t, engine.ContainerSpec{Name: "contract-selected-on", Image: runImage, Command: sleeping()})
			err := w.engine.ContainerTail(w.limit(t, shortLimit), id, engine.LogSelection{Tail: engine.AllLines, Follow: true}, engine.Streams{})
			want(t, "ContainerTail that follows, with a deadline", err, noAnswer)
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Errorf("ContainerTail that follows, with a deadline: got %v, want an error that wraps the passed deadline", err)
			}
			if c := w.inspect(t, id); c.State != engine.StateRunning {
				t.Errorf("state after the followed log: got %q, want %q", c.State, engine.StateRunning)
			}
		}},
		{"followed_log_of_a_container_that_ends", func(s *scene) {
			t, w := s.T, s.world
			e := w.engine
			// F-985: the log is copied from its beginning, and the request
			// returns when the container has stopped. The model keeps one
			// log, so the lines of both streams are compared together.
			id := w.start(t, engine.ContainerSpec{Name: "contract-followed", Image: runImage, Command: exiting()})
			followed := func(request string) {
				var stdout, stderr strings.Builder
				want(t, request, e.ContainerFollow(w.limit(t, requestTimeout), id, engine.Streams{Stdout: &stdout, Stderr: &stderr}), ok)
				lines := strings.Split(strings.TrimSuffix(stdout.String()+stderr.String(), "\n"), "\n")
				slices.Sort(lines)
				if !slices.Equal(lines, []string{"err", "out"}) {
					t.Errorf("%s: got %q and %q, want one line of each output stream without a timestamp", request, stdout.String(), stderr.String())
				}
			}
			followed("ContainerFollow of a container that ends")
			if c := w.inspect(t, id); c.State != engine.StateExited || c.ExitCode != 7 {
				t.Errorf("container after its log has ended: got the state %q and the exit status %d, want %q and 7", c.State, c.ExitCode, engine.StateExited)
			}
			// F-673: the log of a container that has stopped is copied
			// whole, and the request returns.
			followed("ContainerFollow of a container that has exited")
			// F-743.
			want(t, "ContainerFollow of a container that does not exist", e.ContainerFollow(w.request(t), missingID, engine.Streams{}), noContainer)
		}},
		{"followed_log_whose_deadline_passes", func(s *scene) {
			t, w := s.T, s.world
			// F-986.
			id := w.start(t, engine.ContainerSpec{Name: "contract-followed-on", Image: runImage, Command: sleeping()})
			err := w.engine.ContainerFollow(w.limit(t, shortLimit), id, engine.Streams{})
			want(t, "ContainerFollow with a deadline", err, noAnswer)
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Errorf("ContainerFollow with a deadline: got %v, want an error that wraps the passed deadline", err)
			}
			if c := w.inspect(t, id); c.State != engine.StateRunning {
				t.Errorf("state after the followed log: got %q, want %q", c.State, engine.StateRunning)
			}
		}},
		{"wait_whose_deadline_passes", func(s *scene) {
			t, w := s.T, s.world
			// F-512.
			id := w.start(t, engine.ContainerSpec{Name: "contract-waited", Image: runImage, Command: sleeping()})
			_, err := w.engine.ContainerWait(w.limit(t, shortLimit), id)
			want(t, "ContainerWait with a deadline", err, noAnswer)
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Errorf("ContainerWait with a deadline: got %v, want an error that wraps the passed deadline", err)
			}
			if c := w.inspect(t, id); c.State != engine.StateRunning {
				t.Errorf("state after the wait: got %q, want %q", c.State, engine.StateRunning)
			}
		}},
		{"request_whose_context_has_ended", func(s *scene) {
			t, w := s.T, s.world
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			_, err := w.engine.ContainerList(ctx, nil)
			want(t, "ContainerList with a context that has ended", err, noAnswer)
			if !errors.Is(err, context.Canceled) {
				t.Errorf("ContainerList with a context that has ended: got %v, want an error that wraps the cancellation", err)
			}
		}},
		{"kill", func(s *scene) {
			t, w := s.T, s.world
			e := w.engine
			// F-672.
			created := w.create(t, engine.ContainerSpec{Name: "contract-kill-created", Image: runImage, Command: sleeping()})
			want(t, "ContainerKill of a container that was never started", e.ContainerKill(w.request(t), created, engine.SignalTerminate), notRunning)
			// F-531: a process that does not handle SIGTERM ends with 143.
			id := w.start(t, engine.ContainerSpec{Name: "contract-kill", Image: runImage, Command: sleeping(), Init: true, RestartPolicy: engine.RestartAlways})
			want(t, "ContainerKill with SIGTERM", e.ContainerKill(w.request(t), id, engine.SignalTerminate), ok)
			status, err := e.ContainerWait(w.limit(t, requestTimeout), id)
			if err != nil || status != 143 {
				t.Errorf("ContainerWait after SIGTERM: got the status %d and %v, want 143", status, err)
			}
			// F-522, F-523: the signal cancelled the restart manager.
			if c := w.inspect(t, id); c.State != engine.StateExited || c.ExitCode != 143 || c.RestartPolicy != engine.RestartAlways {
				t.Errorf("container after SIGTERM: got the state %q, the exit status %d and the policy %q, want %q, 143 and %q", c.State, c.ExitCode, c.RestartPolicy, engine.StateExited, engine.RestartAlways)
			}
			other := w.start(t, engine.ContainerSpec{Name: "contract-kill-9", Image: runImage, Command: sleeping()})
			want(t, "ContainerKill with SIGKILL", e.ContainerKill(w.request(t), other, engine.SignalKill), ok)
			status, err = e.ContainerWait(w.limit(t, requestTimeout), other)
			if err != nil || status != 137 {
				t.Errorf("ContainerWait after SIGKILL: got the status %d and %v, want 137", status, err)
			}
		}},
		{"update", func(s *scene) {
			t, w := s.T, s.world
			e := w.engine
			// F-086, F-087, F-536.
			id := w.create(t, engine.ContainerSpec{Name: "contract-update", Image: runImage, Command: sleeping()})
			if c := w.inspect(t, id); c.RestartPolicy != engine.RestartNo {
				t.Errorf("policy of a container that names none: got %q, want %q", c.RestartPolicy, engine.RestartNo)
			}
			want(t, "ContainerUpdate of a container that does not run", e.ContainerUpdate(w.request(t), id, engine.RestartAlways), ok)
			if c := w.inspect(t, id); c.RestartPolicy != engine.RestartAlways {
				t.Errorf("policy after the update: got %q, want %q", c.RestartPolicy, engine.RestartAlways)
			}
			want(t, "ContainerUpdate with an empty policy", e.ContainerUpdate(w.request(t), id, ""), ok)
			if c := w.inspect(t, id); c.RestartPolicy != engine.RestartAlways {
				t.Errorf("policy after the empty update: got %q, want %q", c.RestartPolicy, engine.RestartAlways)
			}
			want(t, "ContainerStart", e.ContainerStart(w.request(t), id), ok)
			want(t, "ContainerUpdate of a container that runs", e.ContainerUpdate(w.request(t), id, engine.RestartNo), ok)
			if c := w.inspect(t, id); c.RestartPolicy != engine.RestartNo || c.State != engine.StateRunning {
				t.Errorf("container after the update: got the policy %q and the state %q, want %q and %q", c.RestartPolicy, c.State, engine.RestartNo, engine.StateRunning)
			}
		}},
		{"removal", func(s *scene) {
			t, w := s.T, s.world
			e := w.engine
			// F-656, F-658, F-534.
			id := w.start(t, engine.ContainerSpec{Name: "contract-remove", Image: runImage, Command: sleeping()})
			want(t, "ContainerRemove of a container that runs, without force", e.ContainerRemove(w.request(t), id, engine.RemoveOptions{}), running)
			if c := w.inspect(t, id); c.State != engine.StateRunning {
				t.Errorf("state after the refused removal: got %q, want %q", c.State, engine.StateRunning)
			}
			want(t, "ContainerRemove with force", e.ContainerRemove(w.request(t), id, engine.RemoveOptions{Force: true}), ok)
			_, err := e.ContainerInspect(w.request(t), id)
			want(t, "ContainerInspect after the removal", err, noContainer)
			want(t, "ContainerStart after the removal", e.ContainerStart(w.request(t), id), noContainer)
			want(t, "ContainerRemove a second time", e.ContainerRemove(w.request(t), id, engine.RemoveOptions{Force: true}), noContainer)
			stopped := w.create(t, engine.ContainerSpec{Name: "contract-remove-created", Image: runImage, Command: sleeping()})
			want(t, "ContainerRemove of a container that does not run", e.ContainerRemove(w.request(t), stopped, engine.RemoveOptions{}), ok)
		}},
		{"removals_at_the_same_time", func(s *scene) {
			t, w := s.T, s.world
			// F-657: a removal that another request already performs
			// answers 409. Which of the requests removes the container
			// is not determined, and a request that arrives after the
			// removal finds no container (F-656).
			id := w.start(t, engine.ContainerSpec{Name: "contract-remove-twice", Image: runImage, Command: sleeping()})
			answers := make([]string, 4)
			var group sync.WaitGroup
			for i := range answers {
				ctx := w.request(t)
				group.Go(func() {
					answers[i] = answer(w.engine.ContainerRemove(ctx, id, engine.RemoveOptions{Force: true}))
				})
			}
			group.Wait()
			removed := 0
			for _, got := range answers {
				switch got {
				case ok:
					removed++
				case removalRunning, noContainer:
				default:
					t.Errorf("one of four removals at the same time: got %s, want %s, %s or %s", got, ok, removalRunning, noContainer)
				}
			}
			if removed < 1 {
				t.Errorf("four removals at the same time: got the answers %q, want at least one that removed the container", answers)
			}
			t.Logf("four removals at the same time: %q", answers)
		}},
		{"anonymous_volumes", func(s *scene) {
			t, w := s.T, s.world
			e := w.engine
			// F-128, F-654, F-669.
			keep := w.volume(t, engine.VolumeSpec{Name: "contract-named"})
			id := w.create(t, engine.ContainerSpec{Name: "contract-anonymous", Image: dataImage, Command: sleeping(), Mounts: []engine.Mount{{Type: engine.MountVolume, Source: keep.Name, Target: "/named"}}})
			c := w.inspect(t, id)
			var anonymous string
			for _, m := range c.Mounts {
				if m.Type == engine.MountVolume && m.Target == "/data" {
					anonymous = m.Source
				}
			}
			if anonymous == "" || len(c.Mounts) != 2 {
				t.Fatalf("mounts of the container: got %+v, want the named volume and an anonymous volume at /data", c.Mounts)
			}
			if _, err := e.VolumeInspect(w.request(t), anonymous); err != nil {
				t.Errorf("VolumeInspect of the anonymous volume: got %v, want the volume", err)
			}
			listed, err := e.ContainerList(w.request(t), map[string]string{label: t.Name()})
			if err != nil || len(listed) != 1 || len(listed[0].Mounts) != 2 {
				t.Errorf("listing of the container: got %+v and %v, want the container with its two mounts", listed, err)
			}
			want(t, "ContainerRemove with its volumes", e.ContainerRemove(w.request(t), id, engine.RemoveOptions{Volumes: true}), ok)
			_, err = e.VolumeInspect(w.request(t), anonymous)
			want(t, "VolumeInspect of the anonymous volume after the removal", err, noVolume)
			if _, err := e.VolumeInspect(w.request(t), keep.Name); err != nil {
				t.Errorf("VolumeInspect of the named volume after the removal: got %v, want the volume", err)
			}
		}},
		{"listing_by_labels", func(s *scene) {
			t, w := s.T, s.world
			e := w.engine
			first := w.create(t, engine.ContainerSpec{Name: "contract-list-a", Image: runImage, Command: sleeping(), Labels: map[string]string{"dev.starshift.service": "web"}})
			second := w.start(t, engine.ContainerSpec{Name: "contract-list-b", Image: runImage, Command: sleeping(), Labels: map[string]string{"dev.starshift.service": "worker"}})
			both, err := e.ContainerList(w.request(t), map[string]string{label: t.Name()})
			want(t, "ContainerList", err, ok)
			states := map[string]engine.State{}
			for _, c := range both {
				states[c.ID] = c.State
				if c.Image != runImage || c.Labels[label] != t.Name() || !strings.HasPrefix(c.Name, "contract-list-") {
					t.Errorf("listed container: got %+v, want the image, the label and the name of the creation", c)
				}
			}
			if len(both) != 2 || states[first] != engine.StateCreated || states[second] != engine.StateRunning {
				t.Errorf("ContainerList: got %+v, want the container that was created and the one that runs", both)
			}
			one, err := e.ContainerList(w.request(t), map[string]string{label: t.Name(), "dev.starshift.service": "worker"})
			if err != nil || len(one) != 1 || one[0].ID != second || one[0].Name != "contract-list-b" {
				t.Errorf("ContainerList with two labels: got %+v and %v, want the one container", one, err)
			}
			none, err := e.ContainerList(w.request(t), map[string]string{label: t.Name(), "dev.starshift.service": "other"})
			if err != nil || len(none) != 0 {
				t.Errorf("ContainerList with a value that no container has: got %+v and %v, want none", none, err)
			}
			all, err := e.ContainerList(w.request(t), nil)
			if err != nil || len(all) != 2 {
				t.Errorf("ContainerList without labels: got %+v and %v, want every container of the server", all, err)
			}
		}},
		{"paths_and_uploads", func(s *scene) {
			t, w := s.T, s.world
			e := w.engine
			// F-069, F-070, F-075, F-077, F-782.
			id := w.create(t, engine.ContainerSpec{Name: "contract-paths", Image: runImage, Command: sleeping()})
			stat, err := e.ContainerStatPath(w.request(t), id, "/usr/bin")
			if err != nil || stat.Name != "bin" || !stat.Mode.IsDir() {
				t.Errorf("ContainerStatPath of a directory: got %+v and %v, want the directory bin", stat, err)
			}
			stat, err = e.ContainerStatPath(w.request(t), id, "/usr/bin/sleep")
			if err != nil || stat.Name != "sleep" || !stat.Mode.IsRegular() || stat.LinkTarget != "" {
				t.Errorf("ContainerStatPath of a file: got %+v and %v, want the regular file sleep", stat, err)
			}
			// F-1202: a file and a directory of a container that was never
			// started.
			read, content, err := e.ContainerReadFile(w.request(t), id, "/usr/bin/sleep", 16)
			if err != nil || read.Name != "sleep" || !read.Mode.IsRegular() || int64(len(content)) != min(read.Size, 16) {
				t.Errorf("ContainerReadFile of a file: got %+v, %d bytes and %v, want the regular file sleep and at most 16 bytes of it", read, len(content), err)
			}
			read, content, err = e.ContainerReadFile(w.request(t), id, "/usr/bin", 16)
			if err != nil || !read.Mode.IsDir() || content != nil {
				t.Errorf("ContainerReadFile of a directory: got %+v, %d bytes and %v, want the directory and no content", read, len(content), err)
			}
			want(t, "ContainerUpload before the first start", e.ContainerUpload(w.request(t), id, "/usr/bin", archive(t, "contract.txt")), ok)
			want(t, "ContainerUpload into a file", e.ContainerUpload(w.request(t), id, "/usr/bin/sleep", archive(t, "contract.txt")), badRequest)
			want(t, "ContainerStart", e.ContainerStart(w.request(t), id), ok)
			want(t, "ContainerUpload into a container that runs", e.ContainerUpload(w.request(t), id, "/usr/bin", archive(t, "second.txt")), ok)
		}},
		{"exec", func(s *scene) {
			t, w := s.T, s.world
			e := w.engine
			id := w.create(t, engine.ContainerSpec{Name: "contract-exec", Image: runImage, Command: sleeping()})
			// F-659.
			_, err := e.ExecCreate(w.request(t), id, engine.ExecSpec{Command: echoing()})
			want(t, "ExecCreate in a container that was never started", err, notRunning)
			want(t, "ContainerStart", e.ContainerStart(w.request(t), id), ok)
			_, err = e.ExecCreate(w.request(t), id, engine.ExecSpec{})
			want(t, "ExecCreate without a command", err, badRequest)

			execID, err := e.ExecCreate(w.request(t), id, engine.ExecSpec{Command: echoing(), Stdin: true})
			if err != nil || execID == "" {
				t.Fatalf("ExecCreate: got %q and %v, want an exec", execID, err)
			}
			// F-662.
			before, err := e.ExecInspect(w.request(t), execID)
			if err != nil || before.ID != execID || before.Running || before.Started || before.ExitCode != nil {
				t.Errorf("ExecInspect before the start: got %+v and %v, want an exec that does not run and has no exit status", before, err)
			}
			// F-660.
			const input = "a line for the process\nand a second one\n"
			var stdout, stderr bytes.Buffer
			err = e.ExecStart(w.limit(t, requestTimeout), execID, engine.Streams{Stdin: strings.NewReader(input), Stdout: &stdout, Stderr: &stderr})
			want(t, "ExecStart", err, ok)
			if stdout.String() != input || stderr.String() != "ended\n" {
				t.Errorf("ExecStart: got the output %q and the error output %q, want the input and %q", stdout.String(), stderr.String(), "ended\n")
			}
			after, err := e.ExecInspect(w.request(t), execID)
			if err != nil || after.Running || !after.Started || after.ExitCode == nil || *after.ExitCode != 3 {
				t.Errorf("ExecInspect after the stream ended: got %+v and %v, want the exit status 3", after, err)
			}
			// F-664: a second start is not refused. The engine writes its
			// message into the standard output.
			stdout.Reset()
			stderr.Reset()
			err = e.ExecStart(w.limit(t, requestTimeout), execID, engine.Streams{Stdout: &stdout, Stderr: &stderr})
			want(t, "ExecStart a second time", err, ok)
			if expected := "exec command " + execID + " has already run\r\n"; stdout.String() != expected || stderr.Len() != 0 {
				t.Errorf("ExecStart a second time: got the output %q and the error output %q, want %q and none", stdout.String(), stderr.String(), expected)
			}
			again, err := e.ExecInspect(w.request(t), execID)
			if err != nil || again.ExitCode == nil || *again.ExitCode != 3 {
				t.Errorf("ExecInspect after the second start: got %+v and %v, want the exit status 3 as before", again, err)
			}

			// An exit status of zero is an exit status.
			zero, err := e.ExecCreate(w.request(t), id, engine.ExecSpec{Command: []string{sleep, "0"}})
			want(t, "ExecCreate", err, ok)
			want(t, "ExecStart without streams", e.ExecStart(w.limit(t, requestTimeout), zero, engine.Streams{}), ok)
			ended, err := e.ExecInspect(w.request(t), zero)
			if err != nil || ended.Running || ended.ExitCode == nil || *ended.ExitCode != 0 {
				t.Errorf("ExecInspect of a process that ended with the status 0: got %+v and %v, want the exit status 0", ended, err)
			}

			// F-786.
			broken, err := e.ExecCreate(w.request(t), id, engine.ExecSpec{Command: absent()})
			want(t, "ExecCreate with a program that does not exist", err, ok)
			stdout.Reset()
			want(t, "ExecStart with a program that does not exist", e.ExecStart(w.limit(t, requestTimeout), broken, engine.Streams{Stdout: &stdout}), ok)
			if !strings.HasPrefix(stdout.String(), "OCI runtime exec failed: ") {
				t.Errorf("ExecStart with a program that does not exist: got the output %q, want the message of the engine", stdout.String())
			}
			failed, err := e.ExecInspect(w.request(t), broken)
			if err != nil || failed.Running || failed.Started || failed.ExitCode == nil || *failed.ExitCode != 127 {
				t.Errorf("ExecInspect of a process that could not be started: got %+v and %v, want the exit status 127 and no process that was started", failed, err)
			}

			// The user and the working directory of the process.
			placed, err := e.ExecCreate(w.request(t), id, engine.ExecSpec{Command: placing(), User: "1234:5678", WorkingDir: "/usr/bin"})
			want(t, "ExecCreate with a user and a working directory", err, ok)
			stdout.Reset()
			want(t, "ExecStart with a user and a working directory", e.ExecStart(w.limit(t, requestTimeout), placed, engine.Streams{Stdout: &stdout}), ok)
			if stdout.String() != "1234 1234 1234 1234 /usr/bin\n" {
				t.Errorf("ExecStart with a user and a working directory: got the output %q, want the user 1234 and /usr/bin", stdout.String())
			}

			// F-664, F-665.
			want(t, "ExecStart of an exec that does not exist", e.ExecStart(w.request(t), missingID, engine.Streams{}), noExec)
			_, err = e.ExecInspect(w.request(t), missingID)
			want(t, "ExecInspect of an exec that does not exist", err, noExec)
		}},
		{"exec_whose_deadline_passes", func(s *scene) {
			t, w := s.T, s.world
			e := w.engine
			// F-516: the process is not ended when its client is gone.
			id := w.start(t, engine.ContainerSpec{Name: "contract-exec-long", Image: runImage, Command: sleeping()})
			execID, err := e.ExecCreate(w.request(t), id, engine.ExecSpec{Command: sleeping()})
			want(t, "ExecCreate", err, ok)
			err = e.ExecStart(w.limit(t, shortLimit), execID, engine.Streams{})
			want(t, "ExecStart with a deadline", err, noAnswer)
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Errorf("ExecStart with a deadline: got %v, want an error that wraps the passed deadline", err)
			}
			inspected, err := e.ExecInspect(w.request(t), execID)
			if err != nil || !inspected.Running || inspected.ExitCode != nil {
				t.Errorf("ExecInspect after the deadline: got %+v and %v, want an exec that runs", inspected, err)
			}
			// F-664.
			var stdout bytes.Buffer
			want(t, "ExecStart of an exec that runs", e.ExecStart(w.limit(t, requestTimeout), execID, engine.Streams{Stdout: &stdout}), ok)
			if expected := "exec command " + execID + " is already running\r\n"; stdout.String() != expected {
				t.Errorf("ExecStart of an exec that runs: got the output %q, want %q", stdout.String(), expected)
			}
			// F-663: an exec that was not started goes with the end of the
			// process of its container.
			waiting, err := e.ExecCreate(w.request(t), id, engine.ExecSpec{Command: sleeping()})
			want(t, "ExecCreate", err, ok)
			want(t, "ContainerKill", e.ContainerKill(w.request(t), id, engine.SignalKill), ok)
			if _, err := e.ContainerWait(w.limit(t, requestTimeout), id); err != nil {
				t.Errorf("ContainerWait after SIGKILL: got %v, want the exit status", err)
			}
			want(t, "ExecStart after the end of the container", e.ExecStart(w.request(t), waiting, engine.Streams{}), noExec)
			// F-665.
			want(t, "ContainerRemove with force", e.ContainerRemove(w.request(t), id, engine.RemoveOptions{Force: true}), ok)
			_, err = e.ExecInspect(w.request(t), execID)
			want(t, "ExecInspect after the removal of the container", err, noExec)
		}},
		{"networks", func(s *scene) {
			t, w := s.T, s.world
			e := w.engine
			labels := map[string]string{label: "yes", "dev.starshift.project": "shop"}
			id := w.network(t, engine.NetworkSpec{Name: "contract-net", Labels: labels, Internal: true})
			// F-677, F-725, F-787.
			_, err := e.NetworkCreate(w.request(t), engine.NetworkSpec{Name: "contract-net"})
			want(t, "NetworkCreate with a name in use", err, nameInUse)
			_, err = e.NetworkCreate(w.request(t), engine.NetworkSpec{})
			want(t, "NetworkCreate without a name", err, badRequest)
			found, err := e.NetworkList(w.request(t), map[string]string{"dev.starshift.project": "shop"})
			if err != nil || len(found) != 1 || found[0].ID != id || found[0].Name != "contract-net" || !found[0].Internal || found[0].Driver != "bridge" || found[0].Scope != "local" || found[0].Labels[label] != "yes" {
				t.Errorf("NetworkList by a label: got %+v and %v, want the network with its properties", found, err)
			}
			none, err := e.NetworkList(w.request(t), map[string]string{"dev.starshift.project": "blog"})
			if err != nil || len(none) != 0 {
				t.Errorf("NetworkList with a value that no network has: got %+v and %v, want none", none, err)
			}
			all, err := e.NetworkList(w.request(t), nil)
			if err != nil || !slices.ContainsFunc(all, func(n engine.Network) bool { return n.ID == id }) {
				t.Errorf("NetworkList without labels: got %+v and %v, want the network among them", all, err)
			}

			up := w.start(t, engine.ContainerSpec{Name: "contract-net-up", Image: runImage, Command: sleeping()})
			down := w.create(t, engine.ContainerSpec{Name: "contract-net-down", Image: runImage, Command: sleeping()})
			// F-680, F-788.
			want(t, "NetworkDisconnect of a container that is not attached and runs", e.NetworkDisconnect(w.request(t), id, up), serverError)
			want(t, "NetworkDisconnect of a container that is not attached and does not run", e.NetworkDisconnect(w.request(t), id, down), serverError)
			want(t, "NetworkDisconnect from a network that does not exist", e.NetworkDisconnect(w.request(t), missingID, up), noNetwork)
			want(t, "NetworkDisconnect of a container that does not exist", e.NetworkDisconnect(w.request(t), id, missingID), noContainer)
			want(t, "NetworkDisconnect where neither exists", e.NetworkDisconnect(w.request(t), missingID, missingID), noContainer)
			// F-746, F-747.
			want(t, "NetworkConnect of a container that does not exist", e.NetworkConnect(w.request(t), id, missingID), noContainer)
			want(t, "NetworkConnect where neither exists", e.NetworkConnect(w.request(t), missingID, missingID), noContainer)
			want(t, "NetworkConnect of a container that runs to a network that does not exist", e.NetworkConnect(w.request(t), missingID, up), noNetwork)
			// F-175, F-679.
			want(t, "NetworkConnect of a container that runs", e.NetworkConnect(w.request(t), id, up), ok)
			if c := w.inspect(t, up); !slices.ContainsFunc(c.Networks, func(a engine.Attachment) bool { return a.Network == "contract-net" && a.NetworkID == id }) {
				t.Errorf("networks of the container after the connection: got %+v, want the network among them", c.Networks)
			}
			want(t, "NetworkConnect a second time, running", e.NetworkConnect(w.request(t), id, up), forbidden)
			want(t, "NetworkConnect of a container that does not run", e.NetworkConnect(w.request(t), id, down), ok)
			want(t, "NetworkConnect a second time, not running", e.NetworkConnect(w.request(t), id, down), ok)
			// F-678.
			want(t, "NetworkRemove with an active endpoint", e.NetworkRemove(w.request(t), id), forbidden)
			want(t, "NetworkDisconnect", e.NetworkDisconnect(w.request(t), id, up), ok)
			if c := w.inspect(t, up); slices.ContainsFunc(c.Networks, func(a engine.Attachment) bool { return a.Network == "contract-net" }) {
				t.Errorf("networks of the container after the disconnection: got %+v, want the network no longer among them", c.Networks)
			}
			// F-789: only a container that was never started is attached.
			want(t, "NetworkRemove with a container that was never started", e.NetworkRemove(w.request(t), id), ok)
			want(t, "NetworkRemove a second time", e.NetworkRemove(w.request(t), id), noNetwork)
			want(t, "ContainerStart after the removal of the network", e.ContainerStart(w.request(t), down), notFoundResponse)
			if c := w.inspect(t, down); c.State != engine.StateCreated {
				t.Errorf("state after the failed start: got %q, want %q", c.State, engine.StateCreated)
			}
		}},
		{"networks_with_subnets_by_size", func(s *scene) {
			t, w := s.T, s.world
			// F-171, F-559, F-955: a subnet is asked for by its size, and
			// the listing states the subnets that the engine took and the
			// gateway modes that the request named. NET-001.
			families := func(n engine.Network) (ipv4, ipv6 []string) {
				for _, subnet := range n.Subnets {
					if strings.Contains(subnet, ":") {
						ipv6 = append(ipv6, subnet)
					} else {
						ipv4 = append(ipv4, subnet)
					}
				}
				return ipv4, ipv6
			}
			tests := []struct {
				name string
				spec engine.NetworkSpec
				// ipv4 is the ending of the one IPv4 subnet, or empty where
				// the engine chooses its size. ipv6 is the ending of the
				// one IPv6 subnet, or empty for a network without IPv6.
				ipv4, ipv6 string
				mode       string
			}{
				{name: "contract-sized", spec: engine.NetworkSpec{IPv4Prefix: 24, IPv6Prefix: 64, GatewayMode: engine.GatewayNAT}, ipv4: "/24", ipv6: "/64", mode: engine.GatewayNAT},
				{name: "contract-plain", spec: engine.NetworkSpec{}},
				{name: "contract-sized-4", spec: engine.NetworkSpec{IPv4Prefix: 24, GatewayMode: engine.GatewayNAT}, ipv4: "/24", mode: engine.GatewayNAT},
				{name: "contract-sized-6", spec: engine.NetworkSpec{IPv6Prefix: 64}, ipv6: "/64"},
			}
			for _, test := range tests {
				test.spec.Name = test.name
				test.spec.Labels = map[string]string{label: "yes", "dev.starshift.network": test.name}
				id := w.network(t, test.spec)
				found, err := w.engine.NetworkList(w.request(t), map[string]string{"dev.starshift.network": test.name})
				if err != nil || len(found) != 1 || found[0].ID != id {
					t.Errorf("NetworkList of %s: got %+v and %v, want the one network", test.name, found, err)
					continue
				}
				got := found[0]
				ipv4, ipv6 := families(got)
				sized := len(ipv4) == 1 && strings.HasSuffix(ipv4[0], test.ipv4) &&
					((test.ipv6 == "" && len(ipv6) == 0) || (test.ipv6 != "" && len(ipv6) == 1 && strings.HasSuffix(ipv6[0], test.ipv6)))
				if got.Driver != "bridge" || got.IPv6 != (test.ipv6 != "") || !sized || got.GatewayModeIPv4 != test.mode || got.GatewayModeIPv6 != test.mode || got.Internal {
					t.Errorf("listed network %s: got %+v, want the driver bridge, IPv6 %t, one IPv4 subnet %q, the IPv6 subnet %q and the gateway modes %q",
						test.name, got, test.ipv6 != "", test.ipv4, test.ipv6, test.mode)
				}
				t.Logf("network %s: %+v", test.name, got)
			}
		}},
		{"network_that_does_not_exist_for_a_container_that_does_not_run", func(s *scene) {
			t, w := s.T, s.world
			// F-748, F-780.
			id := w.create(t, engine.ContainerSpec{Name: "contract-net-absent", Image: runImage, Command: sleeping()})
			want(t, "NetworkConnect to a network that does not exist", w.engine.NetworkConnect(w.request(t), missingID, id), ok)
			if c := w.inspect(t, id); !slices.ContainsFunc(c.Networks, func(a engine.Attachment) bool { return a.Network == missingID }) {
				t.Errorf("networks of the container: got %+v, want an entry under the identifier of the request", c.Networks)
			}
			want(t, "ContainerStart", w.engine.ContainerStart(w.request(t), id), notFoundResponse)
		}},
		{"volumes", func(s *scene) {
			t, w := s.T, s.world
			e := w.engine
			labels := map[string]string{"dev.starshift.project": "shop"}
			created := w.volume(t, engine.VolumeSpec{Name: "contract-volume", Labels: labels})
			if created.Name != "contract-volume" || created.Labels["dev.starshift.project"] != "shop" {
				t.Errorf("VolumeCreate: got %+v, want the volume with its label", created)
			}
			// F-667.
			again, err := e.VolumeCreate(w.request(t), engine.VolumeSpec{Name: "contract-volume", Labels: map[string]string{"dev.starshift.project": "blog"}})
			if err != nil || again.Labels["dev.starshift.project"] != "shop" {
				t.Errorf("VolumeCreate under the name of a volume: got %+v and %v, want the volume with its own label", again, err)
			}
			inspected, err := e.VolumeInspect(w.request(t), "contract-volume")
			if err != nil || inspected.Name != "contract-volume" || inspected.Labels["dev.starshift.project"] != "shop" {
				t.Errorf("VolumeInspect: got %+v and %v, want the volume with its label", inspected, err)
			}
			found, err := e.VolumeList(w.request(t), labels)
			if err != nil || len(found) != 1 || found[0].Name != "contract-volume" {
				t.Errorf("VolumeList by a label: got %+v and %v, want the volume", found, err)
			}
			none, err := e.VolumeList(w.request(t), map[string]string{"dev.starshift.project": "blog"})
			if err != nil || len(none) != 0 {
				t.Errorf("VolumeList with a value that no volume has: got %+v and %v, want none", none, err)
			}
			// F-784.
			_, err = e.VolumeInspect(w.request(t), "contract-absent")
			want(t, "VolumeInspect of a volume that does not exist", err, noVolume)
			want(t, "VolumeRemove of a volume that does not exist", e.VolumeRemove(w.request(t), "contract-absent"), noVolume)
			// F-2008.
			if sizes, err := e.VolumeSizes(w.request(t)); err != nil {
				t.Errorf("VolumeSizes: got %v, want no error", err)
			} else if size, reported := sizes["contract-volume"]; !reported || size < 0 {
				t.Errorf("VolumeSizes: got %v, want the size of the volume", sizes)
			}
			// F-539: a container that does not run counts.
			id := w.create(t, engine.ContainerSpec{Name: "contract-volume-user", Image: runImage, Command: sleeping(), Mounts: []engine.Mount{{Type: engine.MountVolume, Source: "contract-volume", Target: "/data", ReadOnly: true}}})
			if c := w.inspect(t, id); len(c.Mounts) != 1 || c.Mounts[0] != (engine.Mount{Type: engine.MountVolume, Source: "contract-volume", Target: "/data", ReadOnly: true}) {
				t.Errorf("mounts of the container: got %+v, want the volume, read-only", c.Mounts)
			}
			want(t, "VolumeRemove of a volume in use", e.VolumeRemove(w.request(t), "contract-volume"), inUse)
			want(t, "ContainerRemove", e.ContainerRemove(w.request(t), id, engine.RemoveOptions{}), ok)
			want(t, "VolumeRemove", e.VolumeRemove(w.request(t), "contract-volume"), ok)
			_, err = e.VolumeInspect(w.request(t), "contract-volume")
			want(t, "VolumeInspect after the removal", err, noVolume)
		}},
		{"connection_cut_during_a_wait", func(s *scene) {
			t, w := s.T, s.world
			// F-512: only the observation ends.
			id := w.start(t, engine.ContainerSpec{Name: "contract-cut-wait", Image: runImage, Command: sleeping()})
			next, err := w.interrupted(t, func(ctx context.Context, e engine.Engine) error {
				_, err := e.ContainerWait(ctx, id)
				return err
			})
			want(t, "ContainerWait over a connection that is cut", err, noAnswer)
			c, err := next.ContainerInspect(w.request(t), id)
			if err != nil || c.State != engine.StateRunning {
				t.Errorf("ContainerInspect on a new connection: got the state %q and %v, want a container that runs", c.State, err)
			}
		}},
		{"connection_cut_during_an_exec", func(s *scene) {
			t, w := s.T, s.world
			// F-516: the process runs on.
			id := w.start(t, engine.ContainerSpec{Name: "contract-cut-exec", Image: runImage, Command: sleeping()})
			execID, err := w.engine.ExecCreate(w.request(t), id, engine.ExecSpec{Command: sleeping()})
			want(t, "ExecCreate", err, ok)
			next, err := w.interrupted(t, func(ctx context.Context, e engine.Engine) error {
				return e.ExecStart(ctx, execID, engine.Streams{})
			})
			want(t, "ExecStart over a connection that is cut", err, noAnswer)
			inspected, err := next.ExecInspect(w.request(t), execID)
			if err != nil || !inspected.Running {
				t.Errorf("ExecInspect on a new connection: got %+v and %v, want an exec that runs", inspected, err)
			}
		}},
		{"variable_that_receives_a_secret", func(s *scene) {
			t, w := s.T, s.world
			// F-147, F-956: the request carries the value of the secret as
			// the value of the variable, the container keeps it, and an
			// inspection returns it as every other value. SCT-016.
			const value = "a value = with signs\nand a second line"
			id := w.start(t, engine.ContainerSpec{
				Name: "contract-secret", Image: runImage, Command: sleeping(),
				Environment: []engine.Variable{
					{Name: "CONTRACT_PLAIN", Value: "plain"},
					{Name: "CONTRACT_SECRET", Secret: secret.New([]byte(value))},
				},
			})
			held := map[string]string{}
			for _, variable := range w.inspect(t, id).Environment {
				if variable.IsSecret() {
					t.Errorf("inspected container: got the variable %s as a secret, want every variable with its value", variable.Name)
				}
				held[variable.Name] = variable.Value
			}
			if held["CONTRACT_PLAIN"] != "plain" || held["CONTRACT_SECRET"] != value {
				t.Errorf("inspected container, environment: got %d variables without the two of the creation with their values, want both", len(held))
			}
			if w.client == nil {
				return
			}
			// The process of the container has the value in its
			// environment. A process of the model has no environment.
			execID, err := w.engine.ExecCreate(w.request(t), id, engine.ExecSpec{Command: []string{shell, "-c", `printf '%s' "$CONTRACT_SECRET"`}})
			want(t, "ExecCreate", err, ok)
			var stdout bytes.Buffer
			want(t, "ExecStart", w.engine.ExecStart(w.limit(t, requestTimeout), execID, engine.Streams{Stdout: &stdout}), ok)
			if stdout.String() != value {
				t.Errorf("variable in the environment of a process of the container: got %d bytes, want the %d bytes of the value", stdout.Len(), len(value))
			}
		}},
		{"image_that_a_registry_names", func(s *scene) {
			t, w := s.T, s.world
			e := w.engine
			none := engine.RegistryAuth{}
			// F-912, F-953: the registry is asked through the engine, and
			// nothing is pulled. IMG-007, IMG-008.
			tests := []struct {
				name      string
				reference string
				auth      engine.RegistryAuth
				// digest is the tag whose digest the answer states, and
				// platforms what it lists.
				digest    string
				platforms []string
			}{
				// A single image manifest: the answer lists no platform.
				{name: "tag", reference: w.tagged(tagPlain), digest: tagPlain},
				{name: "digest", reference: w.pinned(tagPlain), digest: tagPlain},
				{name: "other_tag", reference: w.tagged(tagPeriod), digest: tagPeriod},
				// An image index: the answer lists the platforms that it
				// names, and the digest is the one of the index.
				{name: "tag_of_an_index", reference: w.tagged(tagIndex), digest: tagIndex, platforms: []string{platform()}},
				{name: "digest_of_an_index", reference: w.pinned(tagIndex), digest: tagIndex, platforms: []string{platform()}},
				// IMG-031: credentials that the registry does not ask for
				// change nothing.
				{
					name: "with_credentials", reference: w.tagged(tagPlain), digest: tagPlain,
					auth: engine.RegistryAuth{Registry: w.registry, Username: secret.New([]byte("contract")), Password: secret.New([]byte("a password of the tests"))},
				},
			}
			for _, test := range tests {
				got, err := e.ImageResolve(w.request(t), test.reference, test.auth)
				if err != nil || got.Digest != w.digests[test.digest] || !slices.Equal(got.Platforms, test.platforms) {
					t.Errorf("ImageResolve, %s: got %+v and %v, want the digest %s and the platforms %q", test.name, got, err, w.digests[test.digest], test.platforms)
				}
			}
			if w.digests[tagIndex] == w.digests[tagPlain] {
				t.Errorf("digest of the index: got %s, the digest of its image, want one of its own", w.digests[tagIndex])
			}
			// What the registry does not hold answers 404, with one message
			// for a tag, a digest and a repository.
			absent := map[string]string{
				"a tag that the registry does not hold":        w.tagged("absent"),
				"a digest that the registry does not hold":     w.registry + "/" + repository + "@" + absentDigest,
				"a repository that the registry does not hold": w.registry + "/contract/absent:" + tagPlain,
			}
			for name, reference := range absent {
				_, err := e.ImageResolve(w.request(t), reference, none)
				want(t, "ImageResolve of "+name, err, notFoundResponse)
				var response *engine.ResponseError
				if errors.As(err, &response) && response.Message != "manifest unknown: manifest unknown" {
					t.Errorf("ImageResolve of %s: got the message %q, want %q", name, response.Message, "manifest unknown: manifest unknown")
				}
			}
			_, err := e.ImageResolve(w.request(t), refusedRegistry+"/"+repository+":"+tagPlain, none)
			want(t, "ImageResolve in a registry that refuses the connection", err, serverError)
			wantMessage(t, "ImageResolve in a registry that refuses the connection", err, "", refusal)
			// The question pulled nothing.
			_, err = e.ImageInspect(w.request(t), w.pinned(tagPlain))
			want(t, "ImageInspect after the questions", err, noImage)
		}},
		{"pull", func(s *scene) {
			t, w := s.T, s.world
			e := w.engine
			none := engine.RegistryAuth{}
			drop := func(reference string) {
				t.Cleanup(func() {
					ctx, cancel := context.WithTimeout(context.Background(), requestTimeout)
					defer cancel()
					if got := answer(e.ImageRemove(ctx, reference)); got != ok && got != noImage {
						t.Errorf("removal of the image %s after the test: got %s, want it removed", reference, got)
					}
				})
			}
			// F-549, F-952, F-954, F-959: a pull by digest stores the image
			// under the reference that was pulled, with the platform of
			// the server and the health check that the image declares.
			// IMG-008, IMG-042.
			tests := []struct {
				tag                string
				check, startPeriod bool
			}{
				{tag: tagPlain},
				{tag: tagPeriod, check: true, startPeriod: true},
				{tag: tagCheck, check: true},
				{tag: tagNone},
				{tag: tagLabels},
				// The image of an index is the image for the platform of
				// the server.
				{tag: tagIndex},
			}
			system, architecture, _ := strings.Cut(platform(), "/")
			_, err := e.ImageInspect(w.request(t), w.pinned(tagPlain))
			want(t, "ImageInspect before the pull", err, noImage)
			for _, test := range tests {
				reference := w.pinned(test.tag)
				drop(reference)
				want(t, "ImagePull of "+test.tag, e.ImagePull(w.limit(t, requestTimeout), reference, none), ok)
				got, err := e.ImageInspect(w.request(t), reference)
				if err != nil || got.ID == "" || !slices.Equal(got.References, []string{reference}) || got.OS != system || got.Architecture != architecture ||
					got.HealthCheck != test.check || got.StartPeriod != test.startPeriod {
					t.Errorf("ImageInspect after the pull of %s: got %+v and %v, want the one reference %s, the platform %s, a health check %t and a start period %t",
						test.tag, got, err, reference, platform(), test.check, test.startPeriod)
				}
				if test.tag != tagPlain {
					continue
				}
				// A second pull succeeds and changes nothing. IMG-031: so
				// does one with credentials that the registry does not ask
				// for.
				auth := engine.RegistryAuth{Registry: w.registry, Username: secret.New([]byte("contract")), Password: secret.New([]byte("a password of the tests"))}
				want(t, "ImagePull a second time", e.ImagePull(w.limit(t, requestTimeout), reference, auth), ok)
				again, err := e.ImageInspect(w.request(t), reference)
				if err != nil || again.ID != got.ID || !slices.Equal(again.References, got.References) {
					t.Errorf("ImageInspect after the second pull: got %+v and %v, want the image as before", again, err)
				}
			}
			// F-2001: an inspection states the labels of an image. A
			// container has each of them, apart from those that its
			// creation sets itself. SEC-022.
			if got, err := e.ImageInspect(w.request(t), w.pinned(tagLabels)); err != nil || !maps.Equal(got.Labels, imageLabels()) {
				t.Errorf("labels of the image: got %v and %v, want %v", got.Labels, err, imageLabels())
			}
			labelled := w.start(t, engine.ContainerSpec{
				Name: "contract-labelled", Image: w.pinned(tagLabels), Command: sleeping(),
				Labels: map[string]string{"org.example.replaced": "container"},
			})
			if got := w.inspect(t, labelled).Labels; got["org.example.kept"] != "image" || got["org.example.replaced"] != "container" {
				t.Errorf("labels of the container: got %v, want the one label of the image and the other of the creation", got)
			}
			want(t, "ContainerRemove of the labelled container", e.ContainerRemove(w.request(t), labelled, engine.RemoveOptions{Force: true}), ok)
			// A container is created from the reference that was pulled.
			id := w.start(t, engine.ContainerSpec{Name: "contract-pulled", Image: w.pinned(tagPlain), Command: sleeping()})
			if c := w.inspect(t, id); c.State != engine.StateRunning || c.Image != w.pinned(tagPlain) {
				t.Errorf("container of the pulled image: got the state %q and the image %q, want %q and %q", c.State, c.Image, engine.StateRunning, w.pinned(tagPlain))
			}
			want(t, "ContainerRemove", e.ContainerRemove(w.request(t), id, engine.RemoveOptions{Force: true}), ok)
			// F-952: what the registry does not hold answers 404 before the
			// pull begins, and a registry that refuses the connection 500.
			for name, reference := range map[string]string{
				"ImagePull by a digest that the registry does not hold":       w.registry + "/" + repository + "@" + absentDigest,
				"ImagePull from a repository that the registry does not hold": w.registry + "/contract/absent@" + w.digests[tagPlain],
			} {
				err = e.ImagePull(w.limit(t, requestTimeout), reference, none)
				want(t, name, err, notFoundResponse)
				wantMessage(t, name, err, `failed to resolve reference "`+reference+`": `, reference+": not found")
				_, err = e.ImageInspect(w.request(t), reference)
				want(t, "ImageInspect after "+name, err, noImage)
			}
			err = e.ImagePull(w.limit(t, requestTimeout), refusedRegistry+"/"+repository+"@"+absentDigest, none)
			want(t, "ImagePull from a registry that refuses the connection", err, serverError)
			wantMessage(t, "ImagePull from a registry that refuses the connection", err, `failed to resolve reference "`+refusedRegistry+"/"+repository+"@"+absentDigest+`": `, refusal)
		}},
		{"images", func(s *scene) {
			t, w := s.T, s.world
			e := w.engine
			// F-128.
			data, err := e.ImageInspect(w.request(t), dataImage)
			if err != nil || data.ID == "" || !slices.Contains(data.References, dataImage) || !slices.Equal(data.Volumes, []string{"/data"}) {
				t.Errorf("ImageInspect: got %+v and %v, want the image with its reference and the volume path /data", data, err)
			}
			// F-785.
			_, err = e.ImageInspect(w.request(t), "contract-missing:1")
			want(t, "ImageInspect of an image that the server does not hold", err, noImage)
			want(t, "ImageRemove of an image that the server does not hold", e.ImageRemove(w.request(t), "contract-missing:1"), noImage)
			// F-542: a container that does not run counts.
			w.create(t, engine.ContainerSpec{Name: "contract-image-user", Image: dataImage, Command: sleeping()})
			want(t, "ImageRemove of the last reference of an image in use", e.ImageRemove(w.request(t), dataImage), inUse)
			// F-541.
			spare, err := e.ImageInspect(w.request(t), spareImage)
			if err != nil || !slices.Contains(spare.References, spareImage) || !slices.Contains(spare.References, spareAlias) {
				t.Errorf("ImageInspect of an image with two references: got %+v and %v, want both references", spare, err)
			}
			want(t, "ImageRemove of one of two references", e.ImageRemove(w.request(t), spareAlias), ok)
			left, err := e.ImageInspect(w.request(t), spareImage)
			if err != nil || left.ID != spare.ID || slices.Contains(left.References, spareAlias) || !slices.Contains(left.References, spareImage) {
				t.Errorf("ImageInspect after the removal of one reference: got %+v and %v, want the image under the other reference", left, err)
			}
			_, err = e.ImageInspect(w.request(t), spareAlias)
			want(t, "ImageInspect by the removed reference", err, noImage)
			want(t, "ImageRemove of the last reference", e.ImageRemove(w.request(t), spareImage), ok)
			_, err = e.ImageInspect(w.request(t), spareImage)
			want(t, "ImageInspect after the removal of the image", err, noImage)
		}},
		{"tag", func(s *scene) {
			t, w := s.T, s.world
			e := w.engine
			// The stable tag of a delivered image, and the tag of a second
			// image of the same version (IMG-035).
			pulled := w.pinned(tagCheck)
			stableRepository := "starshift.invalid/contract-production/web"
			stable := stableRepository + ":" + tagCheck
			_, hex, _ := strings.Cut(w.digests[tagCheck], ":")
			second := "starshift.invalid/contract-production/web:sha256-" + hex
			t.Cleanup(func() {
				for _, reference := range []string{stable, second, pulled} {
					ctx, cancel := context.WithTimeout(context.Background(), requestTimeout)
					if got := answer(e.ImageRemove(ctx, reference)); got != ok && got != noImage {
						t.Errorf("removal of the reference %s after the test: got %s, want it removed", reference, got)
					}
					cancel()
				}
			})
			// F-1115: an image that the server does not hold.
			want(t, "ImageTag of an image that the server does not hold", e.ImageTag(w.request(t), pulled, stable), noImage)
			_, err := e.ImageInspect(w.request(t), stable)
			want(t, "ImageInspect of the tag after the refused request", err, noImage)
			want(t, "ImagePull", e.ImagePull(w.limit(t, requestTimeout), pulled, engine.RegistryAuth{}), ok)
			image, err := e.ImageInspect(w.request(t), pulled)
			if err != nil {
				t.Fatalf("ImageInspect after the pull: got %v, want the image", err)
			}
			// F-1114: the image keeps the reference of its pull and gains
			// the tag, and the inspection lists the repository of the tag
			// with the digest of the image as well; a second request
			// changes nothing.
			derived := stableRepository + "@" + image.ID
			for _, attempt := range []string{"first", "second"} {
				want(t, "ImageTag, "+attempt+" request", e.ImageTag(w.request(t), pulled, stable), ok)
				got, err := e.ImageInspect(w.request(t), pulled)
				if err != nil || got.ID != image.ID || !slices.Equal(got.References, sortedOf(pulled, stable, derived)) {
					t.Errorf("ImageInspect after the %s tag request: got %+v and %v, want the image %s with the references %s, %s and %s", attempt, got, err, image.ID, pulled, stable, derived)
				}
				tagged, err := e.ImageInspect(w.request(t), stable)
				if err != nil || tagged.ID != image.ID {
					t.Errorf("ImageInspect by the tag after the %s request: got %+v and %v, want the image %s", attempt, tagged, err, image.ID)
				}
			}
			want(t, "ImageTag with a tag of the digest", e.ImageTag(w.request(t), pulled, second), ok)
			if got, err := e.ImageInspect(w.request(t), pulled); err != nil || !slices.Equal(got.References, sortedOf(pulled, stable, second, derived)) {
				t.Errorf("ImageInspect after the second tag: got %+v and %v, want the references %s, %s, %s and %s", got, err, pulled, stable, second, derived)
			}
			want(t, "ImageRemove of the tag of the digest", e.ImageRemove(w.request(t), second), ok)
			// F-1114: a tag that names another image is moved without an
			// error.
			run, err := e.ImageInspect(w.request(t), runImage)
			if err != nil {
				t.Fatalf("ImageInspect of %s: got %v, want the image", runImage, err)
			}
			want(t, "ImageTag of another image", e.ImageTag(w.request(t), runImage, stable), ok)
			if moved, err := e.ImageInspect(w.request(t), stable); err != nil || moved.ID != run.ID {
				t.Errorf("ImageInspect by the moved tag: got %+v and %v, want the image %s", moved, err, run.ID)
			}
			if left, err := e.ImageInspect(w.request(t), pulled); err != nil || !slices.Equal(left.References, []string{pulled}) {
				t.Errorf("ImageInspect of the image that lost the tag: got %+v and %v, want the one reference %s", left, err, pulled)
			}
			want(t, "ImageTag back to the pulled image", e.ImageTag(w.request(t), pulled, stable), ok)
			// F-541 with the tag: the removal of the reference of the pull
			// leaves the image under the tag, and the reference of the
			// pull no longer names it; the removal of the tag then
			// deletes the image.
			want(t, "ImageRemove of the reference of the pull", e.ImageRemove(w.request(t), pulled), ok)
			if left, err := e.ImageInspect(w.request(t), stable); err != nil || left.ID != image.ID || !slices.Equal(left.References, sortedOf(stable, derived)) {
				t.Errorf("ImageInspect by the tag after the removal of the reference of the pull: got %+v and %v, want the image %s with the references %s and %s", left, err, image.ID, stable, derived)
			}
			_, err = e.ImageInspect(w.request(t), pulled)
			want(t, "ImageInspect by the removed reference of the pull", err, noImage)
			want(t, "ImageRemove of the tag", e.ImageRemove(w.request(t), stable), ok)
			_, err = e.ImageInspect(w.request(t), stable)
			want(t, "ImageInspect after the removal of the image", err, noImage)
		}},
	}
}

// sortedOf returns references in the order in which an inspection of an
// image lists them.
func sortedOf(references ...string) []string {
	slices.Sort(references)
	return references
}

// negotiated returns the API version that the client and a Docker Engine
// of the given version agree on (F-446).
func negotiated(version string) string {
	if version == testserver.EngineMinimum {
		return "1.56"
	}
	return "1.57"
}

// selectedLogs holds what the engine answers to a request for a selected
// part of a log and the model does not tell apart: the two output
// streams, the bounds to the nanosecond, and the lines that arrive while
// a log is followed. slow is a container that has ended after it wrote
// "out" and "err" and, two seconds later, "late".
//
// Spec: OPR-017, OPR-018, OPR-019
func selectedLogs(s *scene, slow string) {
	t, w := s.T, s.world
	e := w.engine
	// copied returns the lines that a selection copies to each stream,
	// without their timestamps, and the timestamp of the last line of the
	// standard output.
	copied := func(request, id string, selection engine.LogSelection) (stdout, stderr string, last time.Time) {
		var out, diagnostics strings.Builder
		want(t, request, e.ContainerTail(w.limit(t, requestTimeout), id, selection, engine.Streams{Stdout: &out, Stderr: &diagnostics}), ok)
		texts := func(log string) string {
			var all strings.Builder
			for line := range strings.Lines(log) {
				stamp, text, _ := strings.Cut(line, " ")
				at, err := time.Parse(time.RFC3339Nano, stamp)
				if err != nil {
					t.Errorf("%s: line %q: got no timestamp of the engine at its beginning: %v", request, line, err)
				}
				last = at
				all.WriteString(text)
			}
			return all.String()
		}
		stderr = texts(diagnostics.String())
		stdout = texts(out.String())
		return stdout, stderr, last
	}
	// F-1032: each output stream reaches the stream of the caller, every
	// line with its timestamp.
	stdout, stderr, late := copied("ContainerTail of two output streams", slow, engine.LogSelection{Tail: engine.AllLines})
	if stdout != "out\nlate\n" || stderr != "err\n" || late.IsZero() {
		t.Errorf("selected log: got %q on the standard output and %q on the standard error, want each stream apart", stdout, stderr)
	}
	// F-1033: both bounds include the line that was stamped at the time
	// that they name, to the nanosecond.
	for _, test := range []struct {
		request   string
		selection engine.LogSelection
		stdout    string
		stderr    string
	}{
		{"ContainerTail since the time of the last line", engine.LogSelection{Tail: engine.AllLines, Since: late}, "late\n", ""},
		{"ContainerTail since a nanosecond after the last line", engine.LogSelection{Tail: engine.AllLines, Since: late.Add(time.Nanosecond)}, "", ""},
		{"ContainerTail until the time of the last line", engine.LogSelection{Tail: engine.AllLines, Until: late}, "out\nlate\n", "err\n"},
		{"ContainerTail until a nanosecond before the last line", engine.LogSelection{Tail: engine.AllLines, Until: late.Add(-time.Nanosecond)}, "out\n", "err\n"},
		// F-1034: the last lines are counted before the bound is applied.
		{"ContainerTail of the last line until a nanosecond before it", engine.LogSelection{Tail: 1, Until: late.Add(-time.Nanosecond)}, "", ""},
		{"ContainerTail of the last line since the time of the first", engine.LogSelection{Tail: 1, Since: late.Add(-time.Minute)}, "late\n", ""},
	} {
		if stdout, stderr, _ := copied(test.request, slow, test.selection); stdout != test.stdout || stderr != test.stderr {
			t.Errorf("%s: got %q on the standard output and %q on the standard error, want %q and %q", test.request, stdout, stderr, test.stdout, test.stderr)
		}
	}

	// F-985 with a selection: a followed log that selects no earlier line
	// copies only what the container writes after the request.
	later := w.start(t, engine.ContainerSpec{Name: "contract-selected-later", Image: runImage, Command: []string{shell, "-c", "echo before; " + sleep + " 4; echo after"}})
	for deadline := time.Now().Add(requestTimeout); ; {
		logs, err := e.ContainerLogs(w.request(t), later, 1)
		if err == nil && len(logs) > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("first line of the container: got %q and %v, want it within %s", logs, err, requestTimeout)
		}
		time.Sleep(100 * time.Millisecond)
	}
	if stdout, stderr, _ := copied("ContainerTail that follows without an earlier line", later, engine.LogSelection{Tail: 0, Follow: true}); stdout != "after\n" || stderr != "" {
		t.Errorf("followed log without an earlier line: got %q and %q, want only the line that was written after the request", stdout, stderr)
	}

	// F-1031: the restart manager counts the starts that it makes.
	restarting := w.start(t, engine.ContainerSpec{Name: "contract-restarting", Image: runImage, Command: []string{shell, "-c", "exit 1"}, RestartPolicy: engine.RestartAlways})
	for deadline := time.Now().Add(requestTimeout); ; {
		if w.inspect(t, restarting).RestartCount > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("restart count of a container that exits at once: got 0 within %s, want a restart", requestTimeout)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// engineOnly holds what the model has no counterpart for: the API
// version, a path that an image of the model does not script, a path of
// the server that does not exist, a text that is no reference, and the
// sessions of the connection.
//
// Spec: HST-039, DAT-024
func engineOnly(s *scene) {
	t, w := s.T, s.world
	e := w.engine
	// F-446.
	if got, expected := w.client.APIVersion(), negotiated(w.version); got != expected {
		t.Errorf("API version with Docker Engine %s: got %s, want %s", w.version, got, expected)
	}
	// F-783: the answer for a path that does not exist is the answer for
	// a container that does not exist, and the client tells them apart.
	id := w.start(t, engine.ContainerSpec{Name: "contract-no-path", Image: runImage, Command: sleeping()})
	_, err := e.ContainerStatPath(w.request(t), id, "/no/such/path")
	want(t, "ContainerStatPath of a path that does not exist", err, notFoundResponse)
	// F-782.
	want(t, "ContainerUpload into a path that does not exist", e.ContainerUpload(w.request(t), id, "/no/such/path", archive(t, "file")), notFoundResponse)
	// F-2000: a missing source of a bind mount is refused and not created.
	// The second request shows that the first created nothing.
	absentSource := engine.ContainerSpec{Name: "contract-no-source", Image: runImage, Command: sleeping(), Mounts: []engine.Mount{{Type: engine.MountBind, Source: "/srv/no-such-source", Target: "/data"}}}
	for range 2 {
		_, err = e.ContainerCreate(w.request(t), absentSource)
		want(t, "ContainerCreate with a bind source that does not exist", err, badRequest)
		wantMessage(t, "ContainerCreate with a bind source that does not exist", err, "invalid mount config for type \"bind\": bind source path does not exist", "/srv/no-such-source")
	}
	// F-791.
	want(t, "ContainerKill with a signal that does not exist", e.ContainerKill(w.request(t), id, "SIGNOPE"), badRequest)
	// F-793: the images of the tests state no command.
	_, err = e.ContainerCreate(w.request(t), engine.ContainerSpec{Name: "contract-no-command", Image: runImage})
	want(t, "ContainerCreate without a command", err, badRequest)
	// F-785: the engine names an image without a tag with the tag latest.
	_, err = e.ImageInspect(w.request(t), "contract-missing")
	want(t, "ImageInspect by a name without a tag", err, noImage)

	// F-985: the engine sends what a process wrote to its standard output
	// and to its standard error as frames of two streams, and each reaches
	// the stream of the caller. A line that the process writes while its
	// log is followed arrives while the container still runs.
	slow := w.start(t, engine.ContainerSpec{Name: "contract-followed-streams", Image: runImage, Command: []string{shell, "-c", "echo out; echo err >&2; " + sleep + " 2; echo late"}})
	early := make(chan time.Time, 1)
	var stdout, stderr strings.Builder
	err = e.ContainerFollow(w.limit(t, requestTimeout), slow, engine.Streams{
		Stdout: writerFunc(func(p []byte) (int, error) {
			select {
			case early <- time.Now():
			default:
			}
			return stdout.Write(p)
		}),
		Stderr: &stderr,
	})
	want(t, "ContainerFollow of two output streams", err, ok)
	if stdout.String() != "out\nlate\n" || stderr.String() != "err\n" {
		t.Errorf("followed log: got %q on the standard output and %q on the standard error, want each stream apart", stdout.String(), stderr.String())
	}
	if first := <-early; time.Since(first) < time.Second {
		t.Errorf("first line of the followed log: got it %s before the end of the request, want it while the container still ran for 2s", time.Since(first).Round(time.Millisecond))
	}
	selectedLogs(s, slow)

	// A pull with a text that is no reference is not sent: the library
	// refuses it. The question to a registry is sent with such a text,
	// and the engine refuses it (F-953).
	err = e.ImagePull(w.request(t), "No Reference", engine.RegistryAuth{})
	want(t, "ImagePull with a text that is no reference", err, "ResponseError, status 0")
	_, err = e.ImageResolve(w.request(t), "No Reference", engine.RegistryAuth{})
	want(t, "ImageResolve with a text that is no reference", err, badRequest)
	wantMessage(t, "ImageResolve with a text that is no reference", err, "invalid reference format", "")

	// HST-039: twelve requests at the same moment are all answered. The
	// connection carries at most eight sessions at the same time, so four
	// of them wait for a place.
	results := make(chan error, 12)
	for range 12 {
		ctx := w.request(t)
		go func() {
			_, err := e.ContainerInspect(ctx, id)
			results <- err
		}()
	}
	for range 12 {
		if err := <-results; err != nil {
			t.Errorf("one of twelve inspections at the same moment: got %v, want the container", err)
		}
	}
}
