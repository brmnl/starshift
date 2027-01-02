package ingress

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/brmnl/starshift/internal/check"
	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/state"
)

// noticeTimeout is the longest wait for the answer of the registry to
// the question for a newer image (ING-002).
const noticeTimeout = 10 * time.Second

// The modules of Caddy that the checks of an image look for: the two
// parts of the switch module, and the module whose version states the
// version of the Caddy distribution (F-1001).
const (
	moduleHandler = "http.handlers.starshift"
	moduleAdmin   = "admin.api.starshift"
	moduleProxy   = "http.handlers.reverse_proxy"
)

// LineTag returns the tag that names the newest published image of a
// line (docs/spec/17-distribution-and-compatibility.md, DST-043).
func LineTag(line int) string { return "line-" + strconv.Itoa(line) }

// Image is the image that the ingress of a server is created from, as it
// was established once for a command.
type Image struct {
	// Reference names the image by its digest.
	Reference string
	// Setting is the value of ingress.image that fixed the image, or
	// empty where the image follows the line.
	Setting string
	// Line is the line that the image follows, or zero for a fixed image.
	Line int
	// Project states that the image is one of the project: its
	// repository is the one that the build names, or the one that a test
	// names in its place.
	Project bool
}

// registryOf returns the registry of a reference, as the finding of an
// unanswered question names it.
func registryOf(reference string) string {
	name, _, _ := strings.Cut(reference, "@")
	first, _, found := strings.Cut(name, "/")
	if !found || !strings.ContainsAny(first, ".:") && first != "localhost" {
		return "docker.io"
	}
	return first
}

// unresolved returns the finding of a question that the registry did not
// answer (ING-002).
func (s *Server) unresolved(reference string, cause error) *FindingError {
	return s.finding(check.IngImageUnresolved,
		fmt.Sprintf("the registry %s did not answer the Docker Engine of %s which image %s names: %v", registryOf(reference), s.Name, reference, cause),
		"an answer of the registry that names the digest of the image",
		"check that the server reaches the registry, or fix an image by its digest with the key ingress.image, then run the command again")
}

// Resolve establishes the image of an ingress that is to be created
// (docs/design/ingress.md, section 7.6; ING-002, ING-003). Where the
// configuration fixes no image, it asks the Docker Engine of the server
// which digest the tag of the highest supported line names in the
// repository; the engine asks the registry and pulls nothing (F-912). A
// fixed image that names a digest needs no question, and a precise tag is
// resolved in the same way. No answer is the finding
// ing.image_unresolved.
func (s *Server) Resolve(ctx context.Context, repository, fixed string) (Image, error) {
	image := Image{Setting: fixed}
	asked := fixed
	if fixed == "" {
		image.Line, image.Project = Line, true
		asked = repository + ":" + LineTag(Line)
	} else {
		name, digest := SplitReference(fixed)
		image.Project = withoutTag(name) == repository
		if digest != "" {
			image.Reference = fixed
			return image, nil
		}
	}
	requestCtx, cancel := s.deadline(ctx)
	descriptor, err := s.Engine.ImageResolve(requestCtx, asked, s.auth(asked))
	cancel()
	switch {
	case lost(err):
		return Image{}, s.unknown(stepImage, false, err)
	case err != nil:
		return Image{}, s.unresolved(asked, err)
	}
	if _, digest := SplitReference("x@" + descriptor.Digest); digest == "" {
		return Image{}, s.unresolved(asked, errors.New("the answer names no digest"))
	}
	image.Reference = withoutTag(asked) + "@" + descriptor.Digest
	return image, nil
}

// withoutTag returns the name of an image without its tag: the
// repository.
func withoutTag(name string) string {
	colon := strings.LastIndexByte(name, ':')
	if colon < 0 || strings.Contains(name[colon:], "/") {
		return name
	}
	return name[:colon]
}

// Latest asks which digest the tag of a line names now, for the notice
// of a newer image (ING-002). The question waits at most 10s and pulls
// nothing. An error means that the question was not answered, which a
// caller reports as unknown and never as a failure.
func (s *Server) Latest(ctx context.Context, recorded string, line int) (string, error) {
	repository, _ := SplitReference(recorded)
	asked := withoutTag(repository) + ":" + LineTag(line)
	requestCtx, cancel := s.Clock.WithTimeout(ctx, noticeTimeout)
	defer cancel()
	descriptor, err := s.Engine.ImageResolve(requestCtx, asked, s.auth(asked))
	if err != nil {
		return "", err
	}
	if _, digest := SplitReference("x@" + descriptor.Digest); digest == "" {
		return "", errors.New("the answer names no digest")
	}
	return descriptor.Digest, nil
}

// hold makes sure that the server holds an image, by a pull of its
// digest where it does not. The pull has no deadline of its own: the end
// of ctx ends it.
func (s *Server) hold(ctx context.Context, reference string) error {
	requestCtx, cancel := s.deadline(ctx)
	_, err := s.Engine.ImageInspect(requestCtx, reference)
	cancel()
	var missing *engine.NoSuchImageError
	switch {
	case err == nil:
		return nil
	case lost(err):
		return s.unknown(stepImage, false, err)
	case !errors.As(err, &missing):
		return fmt.Errorf("the image %s could not be looked up on %s: %w", reference, s.Name, err)
	}
	if err := s.Lock.Check(ctx); err != nil {
		return s.unknown(stepImage, false, err)
	}
	switch err := s.Engine.ImagePull(ctx, reference, s.auth(reference)); {
	case err == nil:
		return nil
	case lost(err):
		return s.unknown(stepImage, true, err)
	default:
		return s.unresolved(reference, err)
	}
}

// Checked is what the checks of an image established.
type Checked struct {
	// Caddy is the version of Caddy in the image, without a leading "v".
	Caddy string
	// Findings are the blocking findings of the checks.
	Findings []check.Finding
	// Replaced and Inherited are the labels of the reserved namespace that
	// the image carries, in ascending order: those that the containers of
	// the ingress replace, and those that they would inherit. With one of
	// these no container was created from the image, and no other check was
	// made (docs/spec/16-security.md, SEC-022).
	Replaced, Inherited []string
}

// reservedLabels is the namespace of the labels of starshift.
const reservedLabels = "dev.starshift."

// reserved sets the reserved labels of an image. The ingress container and
// the helper container carry the same ones.
func (c *Checked) reserved(image engine.Image) {
	for _, name := range slices.Sorted(maps.Keys(image.Labels)) {
		switch {
		case !strings.HasPrefix(name, reservedLabels):
		case name == LabelComponent, name == LabelHash, name == LabelOperation:
			c.Replaced = append(c.Replaced, name)
		default:
			c.Inherited = append(c.Inherited, name)
		}
	}
}

// Check pulls an image by its digest where the server does not hold it,
// and makes the checks of ING-003 that this version holds in a container
// of the image that has no network and no volume of the ingress: the
// platform of the image, the minimum supported version of Caddy, the
// presence of the switch module, and that the image accepts a generated
// configuration, which names the line of the module. The check that the
// image holds the programs cmp, sync, wget and rm is not made yet.
//
// platform is the operating system and the architecture of the server,
// as <os>/<architecture>, or empty where it is not known.
func (s *Server) Check(ctx context.Context, image Image, settings Settings, platform string) (Checked, error) {
	var result Checked
	if err := s.hold(ctx, image.Reference); err != nil {
		return result, err
	}
	requestCtx, cancel := s.deadline(ctx)
	inspected, err := s.Engine.ImageInspect(requestCtx, image.Reference)
	cancel()
	switch {
	case lost(err):
		return result, s.unknown(stepImage, true, err)
	case err != nil:
		return result, fmt.Errorf("the image %s could not be inspected on %s: %w", image.Reference, s.Name, err)
	}
	if result.reserved(inspected); len(result.Inherited) > 0 {
		return result, nil
	}
	fail := func(id, observed, expected, remedy string) {
		result.Findings = append(result.Findings, s.finding(id, observed, expected, remedy).Finding)
	}
	upgrade := "fix an image that holds the switch module of a supported line with the key ingress.image, built by the recipe of the documentation, or remove the key so that the image of the project is used"
	if own := inspected.OS + "/" + inspected.Architecture; platform != "" && inspected.OS != "" && own != platform {
		fail(check.IngImageIncompatible,
			fmt.Sprintf("the image %s is built for %s, and %s is %s", image.Reference, own, s.Name, platform),
			"an image for the platform of the server", upgrade)
		return result, nil
	}

	// The modules of the program, with their versions.
	listed, err := s.helper(ctx, image.Reference, nil, "caddy", "list-modules", "--versions")
	if err != nil {
		return result, err
	}
	modules := map[string]string{}
	for _, line := range strings.Split(listed.output, "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 1 && strings.Contains(fields[0], ".") {
			version := ""
			if len(fields) >= 2 {
				version = fields[1]
			}
			modules[fields[0]] = version
		}
	}
	if listed.code != 0 || len(modules) == 0 {
		fail(check.IngImageIncompatible,
			fmt.Sprintf("the image %s does not list the modules of Caddy: `caddy list-modules` ended with the status %d: %s", image.Reference, listed.code, lastLine([]byte(listed.output))),
			"an image of Caddy", upgrade)
		return result, nil
	}
	result.Caddy = strings.TrimPrefix(modules[moduleProxy], "v")
	if result.Caddy == "" || older(result.Caddy, MinimumCaddy) {
		fail(check.IngVersionBelowMinimum,
			fmt.Sprintf("the image %s holds Caddy %s", image.Reference, orUnknown(result.Caddy)),
			"Caddy "+MinimumCaddy+" or later", upgrade)
	}
	_, handler := modules[moduleHandler]
	_, admin := modules[moduleAdmin]
	if !handler || !admin {
		fail(check.IngModuleMissing,
			fmt.Sprintf("the image %s holds no switch module: `caddy list-modules` lists neither %s nor %s", image.Reference, moduleHandler, moduleAdmin),
			"the switch module of starshift, which makes the traffic switch; there is no other mechanism", upgrade)
		return result, nil
	}

	// The configuration that the ingress would load, with one route, so
	// that the module states whether it accepts the line.
	sample := Site{Project: "starshift", Environment: "check", Services: map[string]Entry{"check": {
		Upstream: &Upstream{Port: httpPort},
		Routes:   []Route{{Hosts: []string{"check.invalid"}, Port: httpPort, TLS: tlsOff, ConnectTimeout: "3s"}},
	}}}
	text := strings.Replace(MainFile(1, settings), "import "+ConfigDir+"/gen/1/sites/*.caddy\n", "", 1) + SiteFile(1, sample, settings.HTTPSPort, settings.AccessLogs())
	archive, err := archiveOf("Caddyfile", []byte(text))
	if err != nil {
		return result, err
	}
	validated, err := s.helper(ctx, image.Reference, archive, "caddy", "validate", "--config", ConfigDir+"/Caddyfile", "--adapter", "caddyfile")
	if err != nil {
		return result, err
	}
	if validated.code != 0 {
		message := lastLine([]byte(validated.output))
		if strings.Contains(message, "line") && strings.Contains(message, "switch module") {
			fail(check.IngModuleIncompatible,
				fmt.Sprintf("the switch module of the image %s is of another line than this build of starshift supports (%s): %s", image.Reference, lines(), message),
				"a switch module of the line "+lines(),
				"use an image of a supported line, or a version of starshift that supports the line of the image")
		} else {
			fail(check.IngImageIncompatible,
				fmt.Sprintf("the image %s does not accept the configuration that the ingress would load: %s", image.Reference, message),
				"an image that accepts the generated configuration", upgrade)
		}
	}
	return result, nil
}

// lines returns the supported lines as a text.
func lines() string {
	texts := make([]string, 0, len(Lines()))
	for _, line := range Lines() {
		texts = append(texts, strconv.Itoa(line))
	}
	return strings.Join(texts, ", ")
}

// orUnknown returns a text, or "of an unknown version" for an empty one.
func orUnknown(text string) string {
	if text == "" {
		return "of an unknown version"
	}
	return text
}

// older reports whether a version of Caddy is below another one. A
// version that cannot be read counts as older.
func older(version, minimum string) bool {
	parse := func(text string) ([3]int, bool) {
		var parts [3]int
		core, _, _ := strings.Cut(text, "-")
		fields := strings.Split(core, ".")
		if len(fields) != 3 {
			return parts, false
		}
		for i, field := range fields {
			n, err := strconv.Atoi(field)
			if err != nil || n < 0 {
				return parts, false
			}
			parts[i] = n
		}
		return parts, true
	}
	have, ok := parse(version)
	need, _ := parse(minimum)
	if !ok {
		return true
	}
	for i := range have {
		if have[i] != need[i] {
			return have[i] < need[i]
		}
	}
	return false
}

// archiveOf returns a tar archive that holds one file.
func archiveOf(name string, content []byte) ([]byte, error) {
	var out bytes.Buffer
	writer := tar.NewWriter(&out)
	if err := writer.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(content)), Typeflag: tar.TypeReg}); err != nil {
		return nil, err
	}
	if _, err := writer.Write(content); err != nil {
		return nil, err
	}
	if err := writer.Close(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// helped is what the program of a helper container left behind.
type helped struct {
	code   int
	output string
}

// helper runs one command in a helper container of an image and removes
// the container with force whatever became of it (docs/design/ingress.md,
// section 6): name starshift-ingress-helper, its label, no network, no
// volume and the restart policy "no". archive, when it is not nil, is
// extracted into the directory of the configuration before the start.
// Every holder of the server-wide lock removes a container of this name
// first.
func (s *Server) helper(ctx context.Context, image string, archive []byte, command ...string) (helped, error) {
	spec := engine.ContainerSpec{
		Name:          HelperName,
		Image:         image,
		Command:       command,
		Labels:        map[string]string{LabelComponent: ComponentHelper, LabelOperation: s.Operation, LabelHash: "1:" + digestOf([]byte(image+"|"+strings.Join(command, " ")))},
		RestartPolicy: engine.RestartNo,
		NoNetwork:     true,
		Security:      engine.Security{NoNewPrivileges: true, CapDrop: []string{"ALL"}},
		Resources:     engine.Resources{PidsLimit: pidsLimit},
	}
	var id string
	for attempt := 1; ; attempt++ {
		if err := s.Lock.Check(ctx); err != nil {
			return helped{}, s.unknown(stepImage, false, err)
		}
		requestCtx, cancel := s.deadline(ctx)
		created, err := s.Engine.ContainerCreate(requestCtx, spec)
		cancel()
		var conflict *engine.ConflictError
		switch {
		case err == nil:
			id = created
		case lost(err):
			return helped{}, s.unknown(stepImage, true, err)
		case errors.As(err, &conflict) && conflict.Reason == engine.ConflictNameInUse && attempt == 1:
			// A helper container of an earlier run holds the name.
			if err := s.clearHelpers(ctx); err != nil {
				return helped{}, err
			}
			continue
		case errors.As(err, &conflict) && conflict.Reason == engine.ConflictNameInUse:
			return helped{}, s.finding(check.NameCollision,
				"a container named "+HelperName+" exists on "+s.Name+" without the label "+LabelComponent+"="+ComponentHelper+", or with the label of a project or environment",
				"the name "+HelperName+" is free, or held by the helper container of starshift",
				"remove or rename that container on the server; starshift never uses, changes or removes it")
		default:
			return helped{}, fmt.Errorf("the helper container of the ingress could not be created on %s: %w", s.Name, err)
		}
		break
	}
	result, err := s.runHelper(ctx, id, archive)
	if removal := s.removeForced(ctx, id); removal != nil {
		return helped{}, removal
	}
	return result, err
}

// clearHelpers removes the helper container of an earlier run.
func (s *Server) clearHelpers(ctx context.Context) error {
	requestCtx, cancel := s.deadline(ctx)
	listed, err := s.Engine.ContainerList(requestCtx, map[string]string{LabelComponent: ComponentHelper})
	cancel()
	switch {
	case lost(err):
		return s.unknown(stepImage, false, err)
	case err != nil:
		return fmt.Errorf("the containers of %s could not be listed: %w", s.Name, err)
	}
	for _, c := range listed {
		if !owned(c, ComponentHelper) {
			continue
		}
		if err := s.removeForced(ctx, c.ID); err != nil {
			return err
		}
	}
	return nil
}

// runHelper starts a helper container that was created, waits for its
// end and returns its exit status and the last lines of its output.
func (s *Server) runHelper(ctx context.Context, id string, archive []byte) (helped, error) {
	step := func(err error) error {
		if lost(err) {
			return s.unknown(stepImage, true, err)
		}
		return fmt.Errorf("the helper container of the ingress on %s: %w", s.Name, err)
	}
	if archive != nil {
		if err := s.Lock.Check(ctx); err != nil {
			return helped{}, s.unknown(stepImage, true, err)
		}
		requestCtx, cancel := s.deadline(ctx)
		err := s.Engine.ContainerUpload(requestCtx, id, ConfigDir, bytes.NewReader(archive))
		cancel()
		if err != nil {
			return helped{}, step(err)
		}
	}
	if err := s.Lock.Check(ctx); err != nil {
		return helped{}, s.unknown(stepImage, true, err)
	}
	requestCtx, cancel := s.deadline(ctx)
	err := s.Engine.ContainerStart(requestCtx, id)
	cancel()
	if err != nil {
		return helped{}, step(err)
	}
	requestCtx, cancel = s.Clock.WithTimeout(ctx, checkTimeout)
	code, err := s.Engine.ContainerWait(requestCtx, id)
	cancel()
	if err != nil {
		return helped{}, step(err)
	}
	requestCtx, cancel = s.deadline(ctx)
	log, err := s.Engine.ContainerLogs(requestCtx, id, 400)
	cancel()
	if err != nil {
		return helped{}, step(err)
	}
	// The engine writes its timestamp before every line.
	var output strings.Builder
	for _, line := range strings.Split(string(log), "\n") {
		if _, text, found := strings.Cut(line, " "); found {
			output.WriteString(text + "\n")
		}
	}
	return helped{code: code, output: output.String()}, nil
}

// NewSettings returns the settings of a new ingress: those of the
// configuration, with the image that was established and with what the
// server states. ipv6 states that the server has IPv6.
func NewSettings(config Config, image Image, ipv6 bool) Settings {
	settings := Settings{
		Format:      state.Format,
		Image:       image.Reference,
		ImageLine:   image.Line,
		Publish:     config.Publish,
		HTTPPort:    config.HTTPPort,
		HTTPSPort:   config.HTTPSPort,
		HTTP3:       config.HTTP3,
		Bind:        config.Bind,
		IPv6:        ipv6,
		StopTimeout: config.StopTimeout.String(),
		MemLimit:    config.MemLimit,
		LogLevel:    config.LogLevel,
		LogMaxSize:  config.LogMaxSize,
		LogMaxFiles: config.LogMaxFiles,
		AccessLog:   &config.AccessLog,
		Limits:      &config.Limits,
	}
	if config.Publish {
		settings.Addresses = Addresses(config.Bind, ipv6)
	}
	if image.Setting != "" {
		setting := image.Setting
		settings.ImageSetting = &setting
	}
	return settings
}
