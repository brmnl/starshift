package cli

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	checks "github.com/brmnl/starshift/internal/check"
	"github.com/brmnl/starshift/internal/config"
	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/hook"
	"github.com/brmnl/starshift/internal/inventory"
	"github.com/brmnl/starshift/internal/localdocker"
	operations "github.com/brmnl/starshift/internal/operation"
	"github.com/brmnl/starshift/internal/output"
	"github.com/brmnl/starshift/internal/publish"
	"github.com/brmnl/starshift/internal/secret"
	worktree "github.com/brmnl/starshift/internal/source"
	"github.com/brmnl/starshift/internal/transfer"
	"github.com/brmnl/starshift/internal/transport"
)

// commandBuild is the command that builds and publishes the versioned
// images (docs/spec/03-build-and-images.md, IMG-022).
const commandBuild = "build"

// The labels that every built image carries
// (docs/spec/03-build-and-images.md, IMG-010).
const (
	labelVersion  = "org.opencontainers.image.version"
	labelRevision = "org.opencontainers.image.revision"
)

// The values of build.source (IMG-011, IMG-012).
const (
	sourceWorkingTree = "working_tree"
)

// dirtyForm is the form of the time in the version of a build with
// uncommitted changes (IMG-010).
const dirtyForm = "20060102T150405Z"

// buildPlan is what a deployment that builds reads from the configuration
// of its environment: the project image and how it is built and
// delivered.
type buildPlan struct {
	// repository is the repository of the project image, and registry its
	// registry address, empty for an image that the local registry
	// delivers (IMG-001, IMG-032).
	repository string
	registry   string
	// services are the enabled application services that run the project
	// image.
	services []string
	// context and dockerfile are the relative paths of build.context and
	// build.dockerfile.
	context    string
	dockerfile string
	target     string
	args       map[string]string
	labels     map[string]string
	platforms  []string
	// workingTree states a build from the directory on disk, and
	// allowDirty that uncommitted changes are allowed (IMG-012).
	workingTree bool
	allowDirty  bool
	builder     string
	provenance  string
	sbom        bool
	// secrets are the names of build.secrets (IMG-014).
	secrets []string
	// port and image are registry.transfer.port and .image.
	port  int
	image string
	// unbuilt names what the configuration needs that this version does
	// not hold yet.
	unbuilt []string
}

// readBuildPlan reads the build of the project image from a valid
// effective configuration.
func readBuildPlan(effective *config.Effective, inv *inventory.Inventory, options deployOptions) buildPlan {
	document := effective.Document
	build := valueAt(document, "build")
	plan := buildPlan{
		repository: textAt(document, "image"),
		registry:   textAt(document, "registry", "server"),
		context:    textAt(build, "context"),
		dockerfile: textAt(build, "dockerfile"),
		target:     textAt(build, "target"),
		args:       textMap(valueAt(build, "args")),
		labels:     textMap(valueAt(build, "labels")),
		platforms:  textList(valueAt(build, "platforms")),
		builder:    textAt(build, "builder"),
		provenance: textAt(build, "provenance"),
		sbom:       textAt(build, "sbom") == "true",
		secrets:    textList(valueAt(build, "secrets")),
		port:       transfer.DefaultPort,
		image:      textAt(document, "registry", "transfer", "image"),
	}
	if plan.repository == "" {
		plan.repository = textAt(document, "project")
	}
	switch {
	case config.RegistryOf(plan.repository) != "":
		plan.registry = config.RegistryOf(plan.repository)
	case plan.registry != "":
		// The repository of an image without a registry address is
		// <registry.server>/<image> (IMG-001).
		plan.repository = plan.registry + "/" + plan.repository
	}
	if plan.context == "" {
		plan.context = "."
	}
	if plan.dockerfile == "" {
		plan.dockerfile = "Dockerfile"
	}
	plan.workingTree = textAt(build, "source") == sourceWorkingTree || options.workingTree
	plan.allowDirty = textAt(build, "allow_dirty") == "true" || options.allowDirty
	if port, err := strconv.Atoi(textAt(document, "registry", "transfer", "port")); err == nil {
		plan.port = port
	}
	for _, service := range inv.Services {
		held := valueAt(document, "services", service.Name)
		if service.Enabled && !service.Stateful && valueAt(held, "build") == nil && textAt(held, "image") == "" {
			plan.services = append(plan.services, service.Name)
		}
	}
	if len(plan.platforms) == 0 {
		for _, name := range plan.services {
			placed, _ := inv.Service(name)
			for _, server := range placed.Servers {
				if held, found := inv.Server(server); found && !slices.Contains(plan.platforms, held.Platform) && held.Platform != "" {
					plan.platforms = append(plan.platforms, held.Platform)
				}
			}
		}
		slices.Sort(plan.platforms)
	}
	if len(plan.platforms) == 0 {
		plan.platforms = []string{"linux/amd64"}
	}
	switch {
	case build != nil && build.Kind == config.KindScalar:
		plan.unbuilt = append(plan.unbuilt, "the key build: false, an image that is never built")
	case plan.registry == "" && plan.image == "":
		plan.unbuilt = append(plan.unbuilt, "a build without a registry and without the key registry.transfer.image: this version of starshift fixes no image of the local registry")
	}
	for _, key := range []string{"ssh", "cache_from", "cache_to"} {
		if filled(valueAt(build, key)) {
			plan.unbuilt = append(plan.unbuilt, "the key build."+key)
		}
	}
	return plan
}

// textMap returns the scalars of a map of the effective configuration.
func textMap(n *config.Node) map[string]string {
	values := map[string]string{}
	if n == nil || n.Kind != config.KindMap {
		return values
	}
	for _, entry := range n.Entries {
		if entry.Value != nil && entry.Value.Kind == config.KindScalar {
			values[entry.Key] = entry.Value.Text
		}
	}
	return values
}

// textList returns the scalars of a list of the effective configuration.
func textList(n *config.Node) []string {
	var values []string
	if n == nil || n.Kind != config.KindList {
		return nil
	}
	for _, item := range n.Items {
		if item != nil && item.Kind == config.KindScalar {
			values = append(values, item.Text)
		}
	}
	return values
}

// built is the image of a deployment that was built and published in
// this invocation.
type built struct {
	version string
	images  []operations.Image
	// registry is the local registry that holds the images, or nil for an
	// image that its registry holds.
	registry *transfer.LocalRegistry
	// publisher publishes to the registry of the image, or is nil for an
	// image without a registry.
	publisher *publish.Publisher
	// imageID is the image ID of the image that this invocation built,
	// empty for an image that was already published (IMG-027).
	imageID string
	// published is the image as its registry holds it, with its release
	// digest; the zero value for an image without a registry.
	published publish.Published
}

// buildRequest is one build, as the hook of a test receives it.
type buildRequest = localdocker.BuildRequest

// publisher runs the phases build, check and publish of a deployment that
// builds (docs/spec/04-deployment-and-releases.md, REL-012): it checks
// the prerequisites of the operator machine, determines the version,
// prepares the source, builds the project image, pushes it to the local
// registry and seals that registry. The registry stays until the
// preflight phase has delivered the images; Close removes it in every
// case.
type publisher struct {
	a       *app
	r       *remote
	plan    buildPlan
	options deployOptions
	docker  *localdocker.Client
	git     worktree.Git
	info    localdocker.Info
	result  built
	// command is the command that builds: deploy or build.
	command string
	// version is the version of the build, once the source is prepared.
	version string
}

// neededBy names the command that needs a prerequisite, for its message
// (IMG-047).
func (p *publisher) neededBy() string {
	if p.command == commandBuild {
		return "needed by the command build"
	}
	return "needed by a deployment that builds"
}

// check checks the prerequisites and reports every one that is missing
// (DST-018, IMG-047), before a build starts and before a server is
// contacted.
func (p *publisher) check(ctx context.Context) error {
	missing, err := p.prerequisites(ctx)
	if err != nil {
		return err
	}
	if len(missing) > 0 {
		_ = p.a.report(missing)
		return &reportedError{err: missing[0]}
	}
	return nil
}

// prerequisites checks what the build and the local registry need on the
// operator machine (IMG-046, IMG-047; DST-017, DST-018) and returns one
// error for each condition that is not met; all are found in one run.
func (p *publisher) prerequisites(ctx context.Context) ([]*exit.StructuredError, error) {
	var missing []*exit.StructuredError
	need := func(condition, cause, key, next string) {
		if key != "" {
			cause += "; the key " + key + " causes the need"
		}
		missing = append(missing, &exit.StructuredError{
			Class:    exit.Refused,
			Code:     exit.BuildPrerequisite,
			Message:  condition,
			Cause:    cause + "; " + p.neededBy(),
			Observed: "nothing was built, no server was contacted, and nothing was changed",
			Next:     []exit.Action{{Action: next}},
		})
	}
	info, err := p.docker.Info(ctx)
	switch {
	case errors.Is(err, localdocker.ErrNotFound):
		need("the docker program is not installed", err.Error(), "", "install the Docker command line with Buildx")
		return missing, nil
	case err != nil:
		if ctx.Err() != nil {
			return nil, err
		}
		need("the docker program gave no answer", err.Error(), "", "check the Docker command line, then run the command again")
		return missing, nil
	}
	p.info = info
	if !info.Engine.Answers {
		need("the Docker Engine of the operator machine cannot be reached", info.Engine.Problem, "", "start the Docker Engine, or select one with DOCKER_HOST or DOCKER_CONTEXT")
		return missing, nil
	}
	if p.a.inv.hooks.build == nil {
		switch {
		case !info.Buildx.Installed || !info.Buildx.Known:
			need("Buildx is not installed", "the docker program lists no Buildx plugin with a version", "", "install Buildx "+localdocker.MinimumBuildx().String()+" or later")
		case !info.Buildx.Version.AtLeast(localdocker.MinimumBuildx()):
			need("Buildx is too old", "Buildx "+info.Buildx.Stated+" is installed, and "+localdocker.MinimumBuildx().String()+" or later is needed", "", "install Buildx "+localdocker.MinimumBuildx().String()+" or later")
		}
		if p.plan.builder != "" {
			builders, err := p.docker.Builders(ctx)
			if err != nil && ctx.Err() != nil {
				return nil, err
			}
			found := slices.ContainsFunc(builders, func(b localdocker.Builder) bool { return b.Name == p.plan.builder && b.Fault() == "" })
			if err != nil || !found {
				need("the builder "+p.plan.builder+" does not exist or cannot be used", "Buildx lists no usable builder of that name", "build.builder", "create the builder with docker buildx create, or remove the key")
			}
		}
	}
	if (len(p.plan.platforms) > 1 || (p.plan.provenance != "" && p.plan.provenance != "false") || p.plan.sbom) && info.Engine.Store != localdocker.StoreContainerd {
		key := "build.platforms"
		if len(p.plan.platforms) <= 1 {
			key = "build.provenance or build.sbom"
		}
		need("the containerd image store is needed", "the Docker Engine of the operator machine does not use it", key, "switch the containerd image store on, or build for one platform without attestations")
	}
	git, err := worktree.Find(p.a.inv.Getenv)
	if err != nil {
		need("git is not installed", err.Error(), "", "install Git, or build with --working-tree and a version in STARSHIFT_VERSION outside a Git work tree")
	}
	p.git = git
	if p.plan.registry != "" {
		// A run that publishes to a registry needs an engine that does not
		// list the registry as insecure (IMG-004, IMG-046), and nothing of
		// the local registry.
		listed := append(slices.Clone(info.Engine.InsecureRegistries), info.Engine.InsecureRanges...)
		finding := checks.Registries("the operator machine", engine.Info{InsecureRegistries: listed}, []string{p.plan.registry})
		if finding.Blocking() {
			missing = append(missing, &exit.StructuredError{
				Class:    exit.Refused,
				Code:     exit.DockerInsecureRegistry,
				Message:  "the Docker Engine of the operator machine lists the registry " + p.plan.registry + " as insecure",
				Cause:    finding.Observed + "; " + p.neededBy() + " and publishes to the registry",
				Observed: "nothing was built, nothing was sent to the registry, no server was contacted, and nothing was changed",
				Next:     []exit.Action{{Action: "remove the entry from insecure-registries in the settings of the Docker daemon of the operator machine, or use another registry"}},
			})
		}
		return missing, nil
	}
	if p.command == commandBuild {
		// The command build starts no local registry (IMG-039).
		return missing, nil
	}
	// A local registry that a killed invocation left may hold the port:
	// it is removed before the port is checked (IMG-037).
	p.removeLeftovers(ctx)
	if !coversLoopback(info.Engine.InsecureRanges) {
		need("the registry settings of the Docker Engine of the operator machine do not cover 127.0.0.1",
			"the local registry is reached without TLS, and the engine lists no range of insecure registries that holds 127.0.0.1", "",
			"add the entry 127.0.0.0/8 to insecure-registries in the settings of the Docker daemon, or configure a registry")
	}
	if !transfer.PortFree(ctx, p.plan.port) {
		need("the port "+strconv.Itoa(p.plan.port)+" is in use on 127.0.0.1 of the operator machine", "the local registry listens there", "registry.transfer.port", "choose a free port with the key registry.transfer.port")
	}
	if err := p.docker.ProvideImage(ctx, p.plan.image); err != nil {
		if ctx.Err() != nil {
			return nil, err
		}
		need("the image of the local registry is absent and cannot be pulled", err.Error(), "registry.transfer.image", "make the image "+p.plan.image+" available to the Docker Engine of the operator machine")
	}
	return missing, nil
}

// errTransferLeft keeps a runtime directory that names a local registry
// for an invocation that uses the local registry.
var errTransferLeft = errors.New("the directory names a local registry that its invocation left, which an invocation that uses the local registry removes")

// keepTransfers keeps a stale runtime directory that names a local
// registry: only an invocation that uses the local registry removes the
// registry, and the directory is the one proof that the invocation which
// created the registry no longer runs (IMG-037).
func keepTransfers(stale transport.Stale) error {
	if len(transfer.Leftovers(stale.Entries)) > 0 {
		return errTransferLeft
	}
	return nil
}

// removeLeftovers removes the local registries that killed invocations of
// the user left on the operator machine, and the tags of their pushes in
// the local image store, each with the runtime directory that names them
// (IMG-037). A registry or a tag that cannot be removed stays with its
// directory, and a later invocation tries again; the check of the port
// reports a registry while it holds the port. A registry of another user
// is not found: its runtime directory is private.
func (p *publisher) removeLeftovers(ctx context.Context) {
	environment := transport.NewEnvironment(p.a.inv.Getenv)
	err := transport.RemoveStaleRuntimeDirs(environment, func(stale transport.Stale) error {
		leftovers, err := transfer.ReadLeftovers(stale.Entries, stale.ReadFile)
		if err != nil {
			return err
		}
		for _, left := range leftovers {
			cleaned, err := transfer.Clean(ctx, p.docker, left)
			for _, tag := range cleaned.Untagged {
				_ = p.a.messages.Notice("Removed the tag " + tag + " from the local image store, which the push of an earlier invocation left.")
			}
			for _, tag := range cleaned.Kept {
				_ = p.a.messages.Notice("The tag " + tag + ", which the push of an earlier invocation left, stays in the local image store: it is the last name of its image, which starshift does not remove.")
			}
			if err != nil {
				return err
			}
			_ = p.a.messages.Notice("Removed the local registry " + cleaned.Container + ", which an earlier invocation left when it was killed or ended at once.")
		}
		return nil
	})
	if err != nil {
		_ = p.a.messages.Debug(fmt.Sprintf("Runtime directories of earlier invocations were not removed: %v.", err))
	}
}

// coversLoopback reports whether the ranges of insecure registries of an
// engine hold 127.0.0.1 (F-951).
func coversLoopback(ranges []string) bool {
	loopback := netip.MustParseAddr("127.0.0.1")
	for _, text := range ranges {
		if prefix, err := netip.ParsePrefix(text); err == nil && prefix.Contains(loopback) {
			return true
		}
	}
	return false
}

// prepared is the source of a build.
type prepared struct {
	version  string
	revision string
	// dir is the absolute path of the directory that is built: the
	// snapshot, or the folder of the configuration file.
	dir string
}

// prepare determines the version and prepares the source (IMG-010 to
// IMG-012).
func (p *publisher) prepare(ctx context.Context, runtime string) (prepared, error) {
	refused := func(message, cause, next string) error {
		return &exit.StructuredError{
			Class: exit.Refused, Code: exit.BuildSourceRefused, Message: message, Cause: cause,
			Observed: "nothing was built, no server was contacted, and nothing was changed",
			Next:     []exit.Action{{Action: next}},
		}
	}
	// The option --version of the command build comes first (IMG-010).
	supplied := p.options.version
	if supplied == "" {
		supplied = p.a.inv.Getenv("STARSHIFT_VERSION")
	}
	if supplied != "" && !validVersion(supplied) {
		return prepared{}, invalidValue(p.a.line.command, quote(supplied)+" in STARSHIFT_VERSION is not a version",
			"a version has 1 to 128 characters: letters, digits, dots, hyphens and underscores, and it begins with a letter or a digit")
	}
	top, err := p.git.WorkTree(ctx, p.r.root)
	inTree := err == nil
	if err != nil && !errors.Is(err, worktree.ErrNoWorkTree) {
		return prepared{}, err
	}
	result := prepared{version: supplied, dir: p.r.root}
	if !inTree {
		if !p.plan.workingTree {
			return prepared{}, refused("the configuration file is not inside a Git work tree", "a build from a snapshot of the commit needs one", "use build.source: working_tree, or --working-tree, with a version in STARSHIFT_VERSION")
		}
		if supplied == "" {
			return prepared{}, refused("no version is given, and the configuration file is not inside a Git work tree", "the version is taken from the commit, and there is none", "supply a version in STARSHIFT_VERSION")
		}
		return result, nil
	}
	commit, err := p.git.Commit(ctx, top)
	if err != nil {
		return prepared{}, err
	}
	result.revision = commit
	changes, err := p.git.Changes(ctx, top)
	if err != nil {
		return prepared{}, err
	}
	shown, more := worktree.Listed(changes)
	list := strings.Join(shown, ", ")
	if more > 0 {
		list += fmt.Sprintf(" and %d more", more)
	}
	if p.plan.workingTree {
		if len(changes) > 0 && !p.plan.allowDirty {
			return prepared{}, refused("the working tree has uncommitted changes or untracked files", list, "commit the changes, or allow them with --allow-dirty or build.allow_dirty")
		}
		if len(changes) > 0 {
			_ = p.a.messages.Warning(fmt.Sprintf("The build includes %d uncommitted or untracked paths: %s.", len(changes), list))
			if supplied == "" {
				result.version = commit + "-dirty-" + p.a.started.UTC().Format(dirtyForm)
			}
		}
		if result.version == "" {
			result.version = commit
		}
		return result, nil
	}
	if result.version == "" {
		result.version = commit
	}
	if len(changes) > 0 {
		_ = p.a.messages.Notice(fmt.Sprintf("%d uncommitted or untracked paths are not part of the build: %s.", len(changes), list))
	}
	// Git names the top directory with every link resolved (F-1120), so
	// the project root is compared in the same form: a project that is
	// reached through a link, such as a temporary folder of macOS, lies
	// in its work tree all the same.
	root, err := filepath.EvalSymlinks(p.r.root)
	if err != nil {
		return prepared{}, fmt.Errorf("resolve the links of the project root: %w", err)
	}
	relative, err := filepath.Rel(top, filepath.Join(root, p.plan.context))
	if err != nil || !filepath.IsLocal(relative) && relative != "." {
		return prepared{}, refused("the build context is outside the Git work tree", "build.context is "+quote(p.plan.context), "correct build.context")
	}
	submodules, err := p.git.Submodules(ctx, top, commit, filepath.ToSlash(relative))
	if err != nil {
		return prepared{}, err
	}
	if len(submodules) > 0 {
		return prepared{}, refused("the build context holds a submodule", strings.Join(submodules, ", "), "use build.source: working_tree")
	}
	// The content of a file that a large-file filter provides depends on
	// the operator machine (IMG-011).
	large, err := p.git.LargeFiles(ctx, top, commit, filepath.ToSlash(relative))
	if err != nil {
		return prepared{}, err
	}
	if len(large) > 0 {
		shown, more := worktree.Listed(large)
		list := strings.Join(shown, ", ")
		if more > 0 {
			list += fmt.Sprintf(" and %d more", more)
		}
		counted := fmt.Sprintf("%d files of the build context have the attribute filter=lfs, and their content", len(large))
		if len(large) == 1 {
			counted = "1 file of the build context has the attribute filter=lfs, and its content"
		}
		_ = p.a.messages.Warning(counted + " in the build depends on the large-file objects available on this machine: " + list + ".")
	}
	folder := "source-" + strings.ToLower(rand.Text())
	if err := makePrivateDir(runtime, folder); err != nil {
		return prepared{}, fmt.Errorf("create the directory of the snapshot: %w", err)
	}
	snapshot := filepath.Join(runtime, folder)
	if err := p.git.Snapshot(ctx, top, commit, snapshot); err != nil {
		return prepared{}, err
	}
	// The folder of the configuration file, within the snapshot.
	within, err := filepath.Rel(top, root)
	if err != nil {
		return prepared{}, fmt.Errorf("find the project root in the work tree: %w", err)
	}
	result.dir = filepath.Join(snapshot, within)
	return result, nil
}

// makePrivateDir creates a folder with the mode 0700 in the runtime
// directory.
func makePrivateDir(runtime, folder string) error {
	root, err := os.OpenRoot(runtime)
	if err != nil {
		return err
	}
	err = root.Mkdir(folder, 0o700)
	return errors.Join(err, root.Close())
}

// present reports an error unless a local path names an entry of the
// directory dir.
func present(dir, path string) error {
	if !filepath.IsLocal(path) && path != "." {
		return fmt.Errorf("the path %s is not local to the folder that is built", quote(path))
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	_, err = root.Lstat(path)
	return errors.Join(err, root.Close())
}

// build builds the project image from the prepared source with the build
// secrets and returns its image ID (IMG-013, IMG-014, IMG-023). The build
// is the step build_image. What it prints passes the filter of the known
// secret values and becomes the lines of output of the step, which the
// presentation shows as its verbosity states and writes to the operation
// log at every verbosity; so does the cause of a failure
// (docs/spec/15-cli-and-output.md, CLI-035; SCT-028).
func (p *publisher) build(ctx context.Context, events *output.Run, src prepared, runtime string, secrets []localdocker.BuildSecret, known *secret.Set) (string, error) {
	contextDir := filepath.Join(src.dir, p.plan.context)
	dockerfile := filepath.Join(contextDir, p.plan.dockerfile)
	// The paths come from the configuration: they are local to the folder
	// that is built, and are looked at through a root of it.
	for _, path := range []struct{ path, key string }{{p.plan.context, "build.context"}, {filepath.Join(p.plan.context, p.plan.dockerfile), "build.dockerfile"}} {
		if err := present(src.dir, path.path); err != nil {
			return "", &exit.StructuredError{
				Class: exit.Refused, Code: exit.BuildSourceRefused,
				Message:  "the source that is built holds no " + path.key + " " + quote(path.path),
				Cause:    err.Error(),
				Observed: "nothing was built, no server was contacted, and nothing was changed",
				Next:     []exit.Action{{Action: "correct " + path.key + ", or commit the file"}},
			}
		}
	}
	labels := map[string]string{}
	for name, value := range p.plan.labels {
		labels[name] = value
	}
	labels[labelVersion] = src.version
	if src.revision != "" {
		labels[labelRevision] = src.revision
	}
	request := localdocker.BuildRequest{
		Builder:    p.plan.builder,
		Context:    contextDir,
		Dockerfile: dockerfile,
		Target:     p.plan.target,
		Args:       p.plan.args,
		Labels:     labels,
		Platforms:  p.plan.platforms,
		Tag:        p.plan.repository + ":" + src.version,
		NoCache:    p.options.noCache,
		Pull:       p.options.pull,
		Provenance: p.plan.provenance,
		SBOM:       p.plan.sbom,
		Metadata:   filepath.Join(runtime, "build-"+strings.ToLower(rand.Text())+".json"),
		Secrets:    secrets,
	}
	if known == nil {
		known = &secret.Set{}
	}
	place := output.Place{Phase: output.PhaseBuild}
	lines := output.NewLines(func(line string) {
		events.Emit(output.StepOutput{Place: place, Step: output.StepBuildImage, Line: line})
	})
	filtered := secret.NewFilter(lines, known)
	request.Output = filtered
	events.Emit(output.StepStarted{Place: place, Step: output.StepBuildImage})
	var id string
	var err error
	if p.a.inv.hooks.build != nil {
		id, err = p.a.inv.hooks.build(ctx, request)
	} else {
		id, err = p.docker.Build(ctx, request, p.info.Engine.Store)
	}
	// What the filter holds back is written, and then the last line that
	// has no line break. The lines never fail a write.
	_ = filtered.Close()
	lines.Flush()
	finished := output.StepFinished{Place: place, Step: output.StepBuildImage, State: output.StateDone}
	if err != nil {
		finished.State = output.StateFailed
	}
	events.Emit(finished)
	if err != nil {
		if ctx.Err() != nil {
			return "", err
		}
		return "", &exit.StructuredError{
			Class: exit.Failed, Code: exit.BuildFailed,
			Message:  "the build of the image " + p.plan.repository + " failed",
			Cause:    redactor(known)(err.Error()),
			Observed: "nothing was published, no server was contacted, and nothing was changed",
			Next:     []exit.Action{{Action: "correct the cause that the output of the build shows, then run the command again"}},
		}
	}
	return id, nil
}

// commandLog records each command of the docker program and of git on the
// operator machine, with its end, in the events of the invocation, which
// write it to the operation log (docs/spec/15-cli-and-output.md, CLI-025,
// CLI-035). The arguments hold no secret value: a build secret reaches
// the program in its environment, and the credentials of a registry in a
// temporary Docker configuration directory or through the standard
// input. Every argument and the outcome pass the filter of the known
// secret values all the same (SCT-028).
type commandLog struct {
	events *output.Run
	known  *secret.Set
}

var (
	_ localdocker.Recorder = commandLog{}
	_ worktree.Recorder    = commandLog{}
)

// Started records the start of a command.
func (c commandLog) Started(command []string) {
	c.events.Emit(output.CommandRun{Arguments: c.filtered(command)})
}

// Ended records the end of a command.
func (c commandLog) Ended(command []string, outcome string, spent time.Duration) {
	c.events.Emit(output.CommandEnded{Arguments: c.filtered(command), Outcome: redactor(c.known)(outcome), Duration: spent})
}

// filtered returns the arguments with every known form of a secret value
// replaced.
func (c commandLog) filtered(command []string) []string {
	redact := redactor(c.known)
	arguments := make([]string, len(command))
	for i, argument := range command {
		arguments[i] = redact(argument)
	}
	return arguments
}

// publish checks the prerequisites, and then builds, checks and publishes
// the project image, and returns it with its version. The phases build,
// check and publish are reported. The entries of pre-build run once the
// version is known not to be published, and those of post-build on the
// image in the local image store, before anything is pushed (IMG-022,
// IMG-024).
func (p *publisher) publish(ctx context.Context, s *session) error {
	operation, resolver, events := s.operation, s.resolver, s.presentation
	// Every command of the docker program from here on is recorded,
	// that of the build, of the publication and of the local registry
	// among them, and every command of git that prepares the source
	// (CLI-035).
	recorder := commandLog{events: events, known: s.known}
	p.docker = p.docker.Recording(recorder)
	s.at = string(output.PhaseValidate)
	if err := p.check(ctx); err != nil {
		return err
	}
	p.git = p.git.Recording(recorder)
	s.at = string(output.PhaseBuild)
	runtime := p.r.runtimeDir
	events.Emit(output.PhaseStarted{Phase: output.PhaseBuild})
	src, err := p.prepare(ctx, runtime)
	p.version = src.version
	s.hooks.Building(src.version, src.dir)
	if err == nil && p.plan.registry != "" {
		err = p.lookup(ctx, runtime, resolver)
	}
	if err != nil {
		events.Emit(output.PhaseFinished{Phase: output.PhaseBuild, State: output.StateFailed})
		return err
	}
	p.result.version = src.version
	if p.result.published.Existing {
		// The version is published: the image is not built again
		// (IMG-027), and no hook point of the build runs (IMG-024).
		events.Emit(output.PhaseFinished{Phase: output.PhaseBuild, State: output.StateSkipped})
		events.Emit(output.PhaseFinished{Phase: output.PhaseCheck, State: output.StateSkipped})
		events.Emit(output.PhaseFinished{Phase: output.PhasePublish, State: output.StateSkipped})
		events.Emit(output.Notice{Text: "The version " + src.version + " of " + p.plan.repository + " is already published as " + p.result.published.Reference + "; it is not built again."})
		p.result.images = []operations.Image{{Services: p.plan.services, Reference: p.result.published.Reference, Registry: p.plan.registry}}
		s.hooks.Built(p.result.published.Reference, p.result.published.Digest, p.platforms())
		return nil
	}
	var secrets []localdocker.BuildSecret
	if secrets, err = p.before(ctx, s); err == nil {
		p.result.imageID, err = p.build(ctx, events, src, runtime, secrets, s.known)
	}
	if err != nil {
		events.Emit(output.PhaseFinished{Phase: output.PhaseBuild, State: output.StateFailed})
		return err
	}
	id := p.result.imageID
	s.hooks.Built(id, "", p.platforms())
	events.Emit(output.PhaseFinished{Phase: output.PhaseBuild, State: output.StateDone})
	if s.hooks.Declared(hook.PostBuild) {
		events.Emit(output.PhaseStarted{Phase: output.PhaseCheck})
		s.at = string(hook.PostBuild)
		if err := s.hooks.RunBuild(ctx, hook.PostBuild, output.PhaseCheck); err != nil {
			events.Emit(output.PhaseFinished{Phase: output.PhaseCheck, State: output.StateFailed})
			return err
		}
		events.Emit(output.PhaseFinished{Phase: output.PhaseCheck, State: output.StateDone})
	} else {
		events.Emit(output.PhaseFinished{Phase: output.PhaseCheck, State: output.StateSkipped})
	}
	s.at = string(output.PhasePublish)
	events.Emit(output.PhaseStarted{Phase: output.PhasePublish})
	if p.plan.registry != "" {
		if err = p.push(ctx, id); err == nil {
			s.hooks.Built(p.result.published.Reference, p.result.published.Digest, p.platforms())
		}
	} else if p.command != commandBuild {
		var pushed transfer.Pushed
		pushed, err = p.deliver(ctx, operation, runtime, id, src.version, s.known)
		p.result.images = []operations.Image{{Services: p.plan.services, Reference: pushed.Reference, Registry: transfer.Registry(p.plan.port)}}
		if err == nil {
			s.hooks.Built(pushed.Reference, pushed.Digest, p.platforms())
		}
	}
	if err != nil {
		events.Emit(output.PhaseFinished{Phase: output.PhasePublish, State: output.StateFailed})
		return err
	}
	if p.plan.registry == "" && p.command == commandBuild {
		// Without a registry the command build publishes nothing (IMG-039).
		events.Emit(output.PhaseFinished{Phase: output.PhasePublish, State: output.StateSkipped})
		return nil
	}
	events.Emit(output.PhaseFinished{Phase: output.PhasePublish, State: output.StateDone})
	return nil
}

// before resolves the build secrets and the secrets of the entries of
// pre-build and post-build, checks that every build secret can be
// delivered to the build, and runs the entries of pre-build. It returns
// the build secrets. A secret that fails ends the command before any
// entry runs and before the build starts (IMG-014; SCT-013).
func (p *publisher) before(ctx context.Context, s *session) ([]localdocker.BuildSecret, error) {
	failures := s.hooks.ResolveBuild(ctx, p.plan.secrets)
	var secrets []localdocker.BuildSecret
	if len(failures) == 0 {
		secrets, failures = buildSecrets(p.plan.secrets, s.resolver)
	}
	if len(failures) > 0 {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		_ = p.a.report(failures)
		return nil, &reportedError{err: failures[0]}
	}
	s.at = string(hook.PreBuild)
	if err := s.hooks.RunBuild(ctx, hook.PreBuild, output.PhaseBuild); err != nil {
		return nil, err
	}
	s.at = string(output.PhaseBuild)
	return secrets, nil
}

// The limits of the build secrets of one build (IMG-014): each value, and
// all values together. An environment variable of Linux holds at most
// 128 KiB, and the environment with the arguments at most the limit of
// the system (F-639).
const (
	buildSecretLimit  = 64 << 10
	buildSecretsLimit = 256 << 10
)

// buildSecrets returns the build secrets of a build with their values,
// which the resolver holds, and an error for each one that cannot be
// delivered to the build: a value with a NUL byte or of more than 64 KiB,
// and the last ones that take the values of the build beyond 256 KiB
// together (IMG-014; SCT-014, SCT-016). No error holds a value.
func buildSecrets(names []string, resolver *secret.Resolver) ([]localdocker.BuildSecret, []*exit.StructuredError) {
	var secrets []localdocker.BuildSecret
	var failures []*exit.StructuredError
	refuse := func(name, why string) {
		failures = append(failures, &exit.StructuredError{
			Class:    exit.Refused,
			Code:     exit.SecretNotDeliverable,
			Message:  "the build secret " + name + " cannot be delivered to the build: " + why,
			Cause:    "a build secret reaches the build in an environment variable, whose value holds no NUL byte and has at most 64 KiB; the build secrets of one build have at most 256 KiB together",
			Observed: "no hook entry ran, nothing was built, no server was contacted, and nothing was changed",
			Next:     []exit.Action{{Action: "give the secret a smaller value without a NUL byte, or remove it from build.secrets"}},
		})
	}
	total := 0
	for _, name := range names {
		if resolver == nil {
			refuse(name, "it is not resolved")
			continue
		}
		value, resolved := resolver.Value(name)
		if !resolved {
			refuse(name, "it is not resolved")
			continue
		}
		size, nul := measure(value)
		switch {
		case nul:
			refuse(name, "its value holds a NUL byte")
		case size > buildSecretLimit:
			refuse(name, "its value is larger than 64 KiB")
		case total+size > buildSecretsLimit:
			refuse(name, "with it the build secrets of the build are larger than 256 KiB together")
		default:
			total += size
			secrets = append(secrets, localdocker.BuildSecret{Name: name, Sealed: value})
		}
	}
	return secrets, failures
}

// measure returns the size of a value and whether it holds a NUL byte.
// It keeps no copy of the value.
func measure(value secret.Value) (int, bool) {
	content := value.Reveal()
	defer clear(content)
	return len(content), bytes.IndexByte(content, 0) >= 0
}

// platforms returns the platforms of the project image: those that its
// registry names, and otherwise those of the build.
func (p *publisher) platforms() []string {
	if named := p.result.published.Platforms; len(named) > 0 {
		return named
	}
	return p.plan.platforms
}

// lookup resolves the credentials of the registry, prepares the
// publication and looks the version tag up before anything is built
// (IMG-027, IMG-030; docs/spec/12-secrets.md, SCT-013). A published
// version with --no-cache or --pull is refused.
func (p *publisher) lookup(ctx context.Context, runtime string, resolver *secret.Resolver) error {
	var auth engine.RegistryAuth
	if resolver != nil {
		found, failures := credentialsOf(p.r.effective, resolver)(ctx, p.plan.registry)
		if len(failures) > 0 {
			_ = p.a.report(failures)
			return &reportedError{err: failures[0]}
		}
		auth = found
	}
	target := publish.Target{
		Registry:   p.plan.registry,
		Repository: p.plan.repository,
		Version:    p.version,
		Runtime:    runtime,
		Store:      p.info.Engine.Store,
		Username:   auth.Username,
		Password:   auth.Password,
	}
	publisher, err := publish.New(ctx, p.docker, target)
	if err != nil {
		return p.publishFailed(ctx, err)
	}
	p.result.publisher = publisher
	found, exists, err := publisher.Lookup(ctx)
	if err != nil {
		return p.publishFailed(ctx, err)
	}
	if !exists {
		return nil
	}
	if p.options.noCache || p.options.pull {
		option := optionNoCache
		if !p.options.noCache {
			option = optionPull
		}
		return &exit.StructuredError{
			Class: exit.Refused, Code: exit.BuildVersionPublished,
			Message:  "the version " + target.Version + " of " + p.plan.repository + " is already published, and --" + option + " asks for a new build",
			Cause:    "the tag " + target.Tag() + " names " + found.Digest + "; a published version is never replaced",
			Observed: "nothing was built, nothing was pushed, no server was contacted, and nothing was changed",
			Next:     []exit.Action{{Action: "build a new version: commit a change, or supply another version"}},
		}
	}
	p.result.published = found
	return nil
}

// push publishes the built image to its registry (IMG-025, IMG-026).
func (p *publisher) push(ctx context.Context, id string) error {
	published, err := p.result.publisher.Publish(ctx, id)
	if err != nil {
		return p.publishFailed(ctx, err)
	}
	p.result.published = published
	p.result.images = []operations.Image{{Services: p.plan.services, Reference: published.Reference, Registry: p.plan.registry}}
	return nil
}

// publishFailed returns the error of a publication to a registry that
// failed: a version tag that names another image, with exit class 4, and
// every other failure with exit class 1.
func (p *publisher) publishFailed(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return err
	}
	var conflict *publish.ConflictError
	if errors.As(err, &conflict) {
		return &exit.StructuredError{
			Class: exit.Refused, Code: exit.PublishTagConflict,
			Message:  "the tag " + conflict.Tag + " names another image than the one that was built",
			Cause:    "the tag names " + conflict.Digest + ", and the built image is " + conflict.ImageID + "; a version tag is never moved",
			Observed: "nothing was pushed, the tag is unchanged, no server was contacted, and nothing was changed; the built image stays in the local image store",
			Next:     []exit.Action{{Action: "build a new version: commit a change, or supply another version"}},
		}
	}
	observed := "nothing was published, no server was contacted, and nothing was changed; the built image stays in the local image store"
	next := "check that the registry " + p.plan.registry + " can be reached from the operator machine and accepts the credentials, then run the command again"
	var failed *publish.Error
	if errors.As(err, &failed) && failed.Pushed {
		observed = "the image was pushed, and the check after the push failed; no server was contacted"
		next = "check what the tag " + p.plan.repository + ":" + p.version + " names in the registry and correct it, then run the command again"
	}
	return &exit.StructuredError{
		Class: exit.Failed, Code: exit.PublishFailed,
		Message:  "the image " + p.plan.repository + " could not be published to its registry",
		Cause:    err.Error(),
		Observed: observed,
		Next:     []exit.Action{{Action: next}},
	}
}

// localRegistryCredential names the credential of the local registry
// among the known secret values. The name of a secret of the
// configuration has no space, so it names no such secret.
const localRegistryCredential = "the credential of the local registry" //nolint:gosec // The text names the credential and holds no value of it.

// deliver starts the local registry, pushes the image and seals the
// registry (IMG-033). The credential of the invocation joins the known
// secret values, so that no output that the invocation relays or records
// shows it in a form that the filter knows (SCT-028).
func (p *publisher) deliver(ctx context.Context, operation, runtime, id, version string, known *secret.Set) (transfer.Pushed, error) {
	failed := func(err error) (transfer.Pushed, error) {
		if ctx.Err() != nil {
			return transfer.Pushed{}, err
		}
		return transfer.Pushed{}, &exit.StructuredError{
			Class: exit.Failed, Code: exit.TransferFailed,
			Message:  "the local registry could not take the image " + p.plan.repository,
			Cause:    err.Error(),
			Observed: "the local registry was removed, no server was contacted, and nothing was changed; the built image stays in the local image store",
			Next:     []exit.Action{{Action: "check that the Docker Engine of the operator machine reaches a port published on 127.0.0.1, then run the command again"}},
		}
	}
	registry, err := transfer.Start(ctx, p.docker, transfer.Settings{Image: p.plan.image, Port: p.plan.port, Operation: operation, Runtime: runtime})
	if err != nil {
		return failed(err)
	}
	p.result.registry = registry
	if known != nil {
		_, credential := registry.Credentials()
		known.Add(localRegistryCredential, credential)
	}
	pushed, err := registry.Push(ctx, id, p.plan.repository, version)
	if err != nil {
		return failed(err)
	}
	if err := registry.Seal(ctx); err != nil {
		return failed(err)
	}
	return pushed, nil
}

// close removes the local registry, where one was started, and the
// temporary Docker configuration directory of a publication.
func (p *publisher) close(ctx context.Context) error {
	var problems []error
	if p.result.publisher != nil {
		problems = append(problems, p.result.publisher.Close())
	}
	if p.result.registry != nil {
		problems = append(problems, p.result.registry.Close(ctx))
	}
	return errors.Join(problems...)
}

// delivery is the local registry as the operation sees it.
type delivery struct {
	registry *transfer.LocalRegistry
}

var _ operations.Delivery = delivery{}

func (d delivery) Registry() string { return d.registry.Registry() }
func (d delivery) Port() int        { return d.registry.Port() }

// Auth returns the credential of the invocation for the local registry.
func (d delivery) Auth() engine.RegistryAuth {
	user, password := d.registry.Credentials()
	return engine.RegistryAuth{Registry: d.registry.Registry(), Username: secret.New([]byte(user)), Password: password}
}

// Delivered removes the local registry once the preflight phase no
// longer needs it (IMG-037). A failure is removed again at the end of the
// command.
func (d delivery) Delivered(ctx context.Context) {
	_ = d.registry.Close(ctx)
}
