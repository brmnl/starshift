package deploy

import (
	"fmt"
	"io/fs"
	"maps"
	"slices"
	"strings"
	"time"

	// The package is named rendered here, because the tests of this
	// package have a function definition.
	rendered "github.com/brmnl/starshift/internal/definition"
	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/ingress"
	"github.com/brmnl/starshift/internal/state"
)

// The labels by which the containers of a project and environment are
// found. Their names are owned by docs/spec/00-overview.md, section 4.4.
const (
	LabelProject     = "dev.starshift.project"
	LabelEnvironment = "dev.starshift.environment"
	LabelService     = "dev.starshift.service"
	LabelRelease     = "dev.starshift.release"
	LabelHash        = rendered.LabelHash
	LabelOperation   = "dev.starshift.operation"
	// LabelCreated is the label of a managed volume and of an asset
	// volume that states when it was created. The engine keeps no such
	// time that lasts (F-670).
	LabelCreated = "dev.starshift.created"
	// LabelRun is the label of a task container. Such a container is no
	// container of a service in the sense of rule R2.
	LabelRun = "dev.starshift.run"

	// reservedLabels begins every label that starshift sets itself.
	reservedLabels = "dev.starshift."
)

// Mode is how the container of an application service is replaced.
type Mode string

// The replacement modes.
const (
	// StartFirst creates the new container before the former one is
	// retired (design, section 5.2). The configuration calls it overlap.
	StartFirst Mode = state.ModeStartFirst
	// StopFirst retires the old container before the new one is created
	// (design, section 5.3).
	StopFirst Mode = state.ModeStopFirst
)

// Check is the kind of the readiness check of a service without a route
// (docs/spec/08-services.md, SVC-015).
type Check int

// The readiness checks.
const (
	// CheckHealth makes a container ready when Docker Engine first
	// reports its health check as healthy: the command check (SVC-017)
	// and the health check of the image (SVC-018).
	CheckHealth Check = iota + 1
	// CheckRunning makes a container ready when it has run for the stable
	// period without a restart (SVC-019).
	CheckRunning
	// CheckHTTP makes a container of a service with a route ready when
	// the HTTP probe from the ingress container has passed as often as
	// the service asks, and a connection to every port of a route could
	// be opened from there (SVC-016, ING-031).
	CheckHTTP
)

// Readiness states how a new container becomes ready.
type Readiness struct {
	// Check is the kind of the check.
	Check Check
	// Timeout is the readiness timeout, counted from the start of the
	// container (SVC-020).
	Timeout time.Duration
	// StablePeriod is the running period of CheckRunning.
	StablePeriod time.Duration
	// Probe is the HTTP probe of CheckHTTP, Interval the time from the
	// end of one probe to the start of the next, and Limit the time
	// allowed for one probe.
	Probe    *rendered.Probe
	Interval time.Duration
	Limit    time.Duration
	// Host is the Host header of a probe whose headers name none: the
	// first host name of the first route (SVC-016).
	Host string
	// Ports are the ports that the routes of the service use, for the
	// connection check of CheckHTTP.
	Ports []int
	// Command makes CheckHTTP wait for the health check of the container
	// as well, which is the command check of the service (SVC-015).
	Command bool
}

// Mount is one mount of a container of a service.
type Mount struct {
	engine.Mount
	// Shared states that several containers may have the mount mounted
	// for writing at the same time (docs/spec/09-stateful-services-and-storage.md,
	// DAT-026). Without it a writable volume or bind mount is exclusive
	// to one container.
	Shared bool
	// External states that the mount is a volume that exists independently
	// of starshift, which never creates, labels or deletes it (DAT-023).
	// A volume without it is a managed volume (DAT-022).
	External bool
}

// Definition is what a container of a service is created from: the
// rendered definition of the service in one release, on one server.
// DefinitionOf returns it for a definition of the package definition.
type Definition struct {
	// Release is the identifier of the release.
	Release string
	// Image is the reference of the image, which names a digest.
	Image string
	// Hash is the definition hash.
	Hash string
	// Entrypoint replaces the entry point of the image when it is not
	// nil. An empty list that is not nil removes the entry point
	// (SVC-004).
	Entrypoint []string
	// Command replaces the command of the image when it is not empty.
	Command []string
	// WorkingDir is the working directory. Empty means that of the image.
	WorkingDir string
	// Environment holds the environment variables of the container: the
	// release metadata variables (SVC-007) and those of the configuration
	// in effect on the server (SVC-005).
	Environment []engine.Variable
	// User is the user of the process. Empty means that of the image
	// (SVC-041).
	User string
	// Hostname is the host name of the container. Empty means the name
	// of the service (SVC-013).
	Hostname string
	// Labels are the labels of the user. The labels of the namespace
	// dev.starshift. are set by the procedure.
	Labels map[string]string
	// Init runs the init process of Docker in the container (SVC-027).
	Init bool
	// HealthCheck is the health check that the container is created with
	// (SVC-017, SVC-018).
	HealthCheck engine.HealthCheck
	// RestartPolicy is the restart policy of the container (SVC-028), and
	// RestartRetries the highest number of restarts in a row under
	// on-failure, or zero.
	RestartPolicy  engine.RestartPolicy
	RestartRetries int
	// StopSignal is the stop signal. Empty means that of the image.
	StopSignal string
	// StopTimeout is the time that the process gets after its stop
	// signal (SVC-026).
	StopTimeout time.Duration
	// Resources are the resource limits (SVC-036, SVC-038).
	Resources engine.Resources
	// Security holds the safety settings (SVC-038 to SVC-042).
	Security engine.Security
	// Logging is the logging configuration (SVC-034).
	Logging engine.Logging
	// Networks are all the networks of the container, each with its
	// aliases.
	Networks []engine.Attachment
	// Mounts are the volumes and the paths of the server that the
	// container uses.
	Mounts []Mount
	// Ports are the published ports.
	Ports []engine.Port
	// Readiness states how a container of the definition becomes ready.
	Readiness Readiness
	// Routes holds the routes of the service as the site record of the
	// ingress takes them, and Drain its drain timeout (ING-020, ING-032).
	// Both are empty for a service without a route. IngressNetwork names
	// the ingress network among Networks: a container of the definition
	// carries its upstream alias there (NET-012).
	Routes         []ingress.Route
	Drain          time.Duration
	IngressNetwork string
	// Files holds the secrets that the container receives as files, each
	// with its value (docs/spec/12-secrets.md, SCT-018). Rule R3 copies
	// them into the container before its first start.
	Files []File
	// Unresolved names the secrets that the environment or the files
	// refer to and that have no value in the definition. No container is
	// created from a definition that names one.
	Unresolved []string
}

// File is one secret that a container receives as a file: the name of the
// secret, the absolute path of the file in the container, its mode and
// the value (docs/spec/12-secrets.md, SCT-017 and SCT-018). The value
// leaves through the archive of the upload alone.
type File struct {
	Secret string
	Path   string
	Mode   fs.FileMode
	Value  engine.Secret
}

// DefinitionOf returns what the procedures create a container from, for
// the complete definition of the container of an application service on
// one server. Every property of the container comes from that definition;
// a procedure adds the name of the container and the labels of the
// namespace dev.starshift. only.
//
// The container of a stateful service belongs to no release: its
// definition names none, its container carries no label of a release, and
// its environment holds no variable of one (docs/spec/08-services.md,
// SVC-007). Its procedures take it in a StatefulService.
//
// An error is the error of the definition for a container whose
// environment refers to a secret: the caller delivers none.
// DefinitionWith returns the definition of such a container.
func DefinitionOf(c rendered.Container) (Definition, error) {
	spec, err := c.Spec()
	if err != nil {
		return Definition{}, err
	}
	return joined(c, spec), nil
}

// Routes returns the routes of a container as the ingress records them.
func Routes(c rendered.Container) []ingress.Route {
	var routes []ingress.Route
	for _, route := range c.Routes {
		routes = append(routes, ingress.Route{
			Hosts: slices.Clone(route.Hosts), Paths: slices.Clone(route.Paths), StripPrefix: route.StripPrefix, Port: route.Port,
			TLS: route.TLS, RedirectToHTTPS: route.RedirectToHTTPS,
			ConnectTimeout: route.ConnectTimeout.String(), ResponseHeaderTimeout: route.ResponseHeaderTimeout.String(),
			Snippets: []string{}, Files: []string{},
			AccessLog: ingress.AccessLog{
				Off: route.AccessLog.Off, RequestHeaders: slices.Clone(route.AccessLog.RequestHeaders), ResponseHeaders: slices.Clone(route.AccessLog.ResponseHeaders),
				MaskClientAddress: route.AccessLog.MaskClientAddress, RedactQuery: route.AccessLog.RedactQuery,
			},
		})
	}
	return routes
}

// DefinitionWith returns what the procedures create a container from, as
// DefinitionOf does, for a container whose environment may refer to
// secrets: each such variable receives the value that secrets returns
// (docs/spec/12-secrets.md, SCT-016).
//
// A secret that the function holds no value for is named in Unresolved,
// and the definition holds no value of it. Such a definition serves the
// comparison of a service with what its server holds, which looks at the
// definition hash and the image alone, and the record of a service for
// which the run creates no container; no container is created from it.
// With a nil function every secret is unresolved.
func DefinitionWith(c rendered.Container, secrets rendered.Secrets) Definition {
	spec, missing := c.SpecWith(secrets)
	d := joined(c, spec)
	for _, file := range c.Definition.SecretFiles {
		var value engine.Secret
		resolved := false
		if secrets != nil {
			value, resolved = secrets(file.Secret)
		}
		if !resolved || value == nil {
			missing = append(missing, file.Secret)
			continue
		}
		d.Files = append(d.Files, File{Secret: file.Secret, Path: file.Target, Mode: file.Permissions(), Value: value})
	}
	slices.Sort(missing)
	d.Unresolved = slices.Compact(missing)
	return d
}

// joined joins the specification of a container with what the procedures
// need beside it.
func joined(c rendered.Container, spec engine.ContainerSpec) Definition {
	d := Definition{
		Release:        c.Release,
		Image:          spec.Image,
		Hash:           c.Hash,
		Entrypoint:     spec.Entrypoint,
		Command:        spec.Command,
		WorkingDir:     spec.WorkingDir,
		Environment:    spec.Environment,
		User:           spec.User,
		Hostname:       spec.Hostname,
		Labels:         spec.Labels,
		Init:           spec.Init,
		HealthCheck:    spec.HealthCheck,
		RestartPolicy:  spec.RestartPolicy,
		RestartRetries: spec.RestartRetries,
		StopSignal:     spec.StopSignal,
		StopTimeout:    spec.StopTimeout,
		Resources:      spec.Resources,
		Security:       spec.Security,
		Logging:        spec.Logging,
		Networks:       spec.Networks,
		Ports:          spec.Ports,
		Readiness:      Readiness{Timeout: c.Readiness.Timeout, StablePeriod: c.Readiness.StablePeriod},
	}
	switch c.Readiness.Check {
	case rendered.CheckCommand, rendered.CheckImage:
		// Both are ready when Docker first reports healthy.
		d.Readiness.Check = CheckHealth
	case rendered.CheckRunning:
		d.Readiness.Check = CheckRunning
	case rendered.CheckHTTP:
		d.Readiness.Check = CheckHTTP
		d.Readiness.Probe = c.Readiness.Probe
		d.Readiness.Interval, d.Readiness.Limit = c.Readiness.Interval, c.Readiness.Limit
		d.Readiness.Command = c.Readiness.Command
	}
	d.Routes = Routes(c)
	for _, route := range c.Routes {
		if !slices.Contains(d.Readiness.Ports, route.Port) {
			d.Readiness.Ports = append(d.Readiness.Ports, route.Port)
		}
	}
	// The drain timeout applies to a service with a route, and to one
	// whose routes a release withdraws (ING-023).
	d.Drain = c.Drain
	if len(c.Routes) > 0 {
		d.IngressNetwork = rendered.IngressNetwork(c.Project, c.Environment)
		d.Readiness.Host = c.Routes[0].Hosts[0]
	}
	// A mount is shared, and a volume external, where the definition says
	// so (DAT-023, DAT-026).
	for _, mount := range spec.Mounts {
		same := func(m rendered.Mount) bool {
			return m.Type == string(mount.Type) && m.Source == mount.Source && m.Target == mount.Target
		}
		shared := slices.ContainsFunc(c.Definition.Mounts, func(m rendered.Mount) bool { return m.Shared && same(m) })
		external := slices.ContainsFunc(c.Definition.Mounts, func(m rendered.Mount) bool { return m.External && same(m) })
		d.Mounts = append(d.Mounts, Mount{Mount: mount, Shared: shared, External: external})
	}
	return d
}

// Target names one service of a project and environment.
type Target struct {
	// Namespace is the project and the environment.
	Namespace state.Namespace
	// Name is the name of the service.
	Name string
}

// Service is the wanted state of one application service on one server:
// a container of the definition runs and is current.
type Service struct {
	Target
	// Mode is the replacement mode of the service.
	Mode Mode
	// Definition is the definition of the wanted release.
	Definition Definition
	// Recreate makes the service count as different while its current
	// container was not created for the wanted release, also where the
	// definition hash and the image are equal (design, section 5.1, step
	// 3).
	Recreate bool
	// Former is the definition of the release of the container that a
	// stop-first replacement retires, or nil. When the new container
	// fails, a container of this definition is created in its place
	// (design, section 5.3, step 5). It is used when its release is the
	// release of the retired container, or when that container carries
	// its definition hash and its image.
	Former *Definition
	// RoutedBefore states that the records of the server hold routes for
	// the service. A run of a service without a route reads the ingress
	// only then: where it still holds an entry for the service, the
	// routes are withdrawn (design, section 5.2).
	RoutedBefore bool
	// Withheld names the secrets for which the definition of the release
	// of the retired container is not given as Former: the configuration
	// no longer gives them to the service on the server
	// (docs/spec/12-secrets.md, SCT-026). When the new container fails,
	// nothing is created in its place, and the error states why
	// (docs/spec/04-deployment-and-releases.md, REL-016).
	Withheld []string
}

// InputError reports a value of the input of a procedure that is not
// valid. Nothing reached a server.
type InputError struct {
	// Field names the value.
	Field string
	// Problem states what is wrong with it.
	Problem string
}

// Error names the value and the problem.
func (e *InputError) Error() string {
	return fmt.Sprintf("deploy: %s: %s", e.Field, e.Problem)
}

// validate checks the names of the target, so that they can become part
// of a path and of a container name.
func (t Target) validate() error {
	switch {
	case !state.ValidName(t.Namespace.Project()) || !state.ValidName(t.Namespace.Environment()):
		return &InputError{Field: "namespace", Problem: "the project or the environment has no valid name"}
	case !state.ValidName(t.Name):
		return &InputError{Field: "service", Problem: "the name is not valid"}
	}
	return nil
}

// validate checks the wanted state of a service.
func (s Service) validate() error {
	if err := s.Target.validate(); err != nil {
		return err
	}
	if s.Mode != StartFirst && s.Mode != StopFirst {
		return &InputError{Field: "mode", Problem: "the replacement mode is neither start-first nor stop-first"}
	}
	if err := s.Definition.validate("definition"); err != nil {
		return err
	}
	if s.Former != nil {
		return s.Former.validate("former definition")
	}
	return nil
}

// validate checks the definition of an application service. field names
// it in the error.
func (d Definition) validate(field string) error {
	if !state.ValidRelease(d.Release) {
		return &InputError{Field: field, Problem: "the release identifier has not its form"}
	}
	return d.complete(field)
}

// complete checks what the definition of every service holds, whatever
// its kind. field names the definition in the error.
func (d Definition) complete(field string) error {
	problem := ""
	switch {
	case d.Image == "":
		problem = "the image reference is empty"
	case d.Hash == "":
		problem = "the definition hash is empty"
	case d.RestartPolicy == "":
		problem = "the restart policy is empty"
	case d.StopTimeout <= 0:
		problem = "the stop timeout is not above zero"
	case d.Readiness.Timeout <= 0:
		problem = "the readiness timeout is not above zero"
	case d.Readiness.Check != CheckHealth && d.Readiness.Check != CheckRunning && d.Readiness.Check != CheckHTTP:
		problem = "the readiness check is of no known kind"
	case d.Readiness.Check == CheckHTTP && (d.Readiness.Probe == nil || d.Readiness.Probe.Passes < 1 || d.Readiness.Limit <= 0 || d.Readiness.Interval <= 0):
		problem = "the HTTP probe is not complete"
	case (d.Readiness.Check == CheckHTTP) != d.routed():
		problem = "the HTTP probe and the routes do not belong together"
	case d.routed() && d.IngressNetwork == "":
		problem = "the ingress network of a service with a route is not named"
	case d.Readiness.Check == CheckRunning && (d.Readiness.StablePeriod <= 0 || d.Readiness.StablePeriod >= d.Readiness.Timeout):
		problem = "the stable period is not above zero and below the readiness timeout"
	}
	for name := range d.Labels {
		if strings.HasPrefix(name, reservedLabels) {
			problem = "a label of the user lies in the reserved namespace " + reservedLabels
		}
	}
	if problem != "" {
		return &InputError{Field: field, Problem: problem}
	}
	return nil
}

// selection returns the labels by which the containers of the service are
// found.
func (t Target) selection() map[string]string {
	return map[string]string{
		LabelProject:     t.Namespace.Project(),
		LabelEnvironment: t.Namespace.Environment(),
		LabelService:     t.Name,
	}
}

// spec returns what a container of the definition is created from, under
// the given name and for the given operation. The labels of starshift are
// each set explicitly and win over a label of the user (SVC-014).
func (d Definition) spec(target Target, name, operation string) engine.ContainerSpec {
	labels := make(map[string]string, len(d.Labels)+6)
	for key, value := range d.Labels {
		labels[key] = value
	}
	for key, value := range target.selection() {
		labels[key] = value
	}
	// A label that does not apply is absent (docs/spec/00-overview.md,
	// section 4.4): the container of a stateful service names no release.
	delete(labels, LabelRelease)
	if d.Release != "" {
		labels[LabelRelease] = d.Release
	}
	labels[LabelHash] = d.Hash
	labels[LabelOperation] = operation

	hostname := d.Hostname
	if hostname == "" {
		hostname = target.Name
	}
	mounts := make([]engine.Mount, 0, len(d.Mounts))
	for _, mount := range d.Mounts {
		mounts = append(mounts, mount.Mount)
	}
	spec := engine.ContainerSpec{
		Name:           name,
		Image:          d.Image,
		Entrypoint:     slices.Clone(d.Entrypoint),
		Command:        append([]string(nil), d.Command...),
		WorkingDir:     d.WorkingDir,
		Environment:    slices.Clone(d.Environment),
		User:           d.User,
		Hostname:       hostname,
		Labels:         labels,
		Init:           d.Init,
		HealthCheck:    d.HealthCheck,
		RestartPolicy:  d.RestartPolicy,
		RestartRetries: d.RestartRetries,
		StopSignal:     d.StopSignal,
		StopTimeout:    d.StopTimeout,
		Resources:      d.Resources,
		Security:       d.Security,
		Logging:        d.Logging,
		Networks:       append([]engine.Attachment(nil), d.Networks...),
		Mounts:         mounts,
		Ports:          append([]engine.Port(nil), d.Ports...),
	}
	// A container of a service with a route carries its upstream alias on
	// the ingress network, and no other alias there (NET-012).
	for i, attachment := range spec.Networks {
		if d.IngressNetwork != "" && attachment.Network == d.IngressNetwork {
			spec.Networks[i].Aliases = []string{aliasOf(target, name)}
		}
	}
	// The specification shares no list and no map with the definition.
	spec.HealthCheck.Command = slices.Clone(d.HealthCheck.Command)
	spec.Security.CapDrop = slices.Clone(d.Security.CapDrop)
	spec.Security.CapAdd = slices.Clone(d.Security.CapAdd)
	spec.Logging.Options = maps.Clone(d.Logging.Options)
	return spec
}

// suffixAlphabet holds the characters of the suffix of a container name.
const suffixAlphabet = "abcdefghijklmnopqrstuvwxyz0123456789"

// suffixLength is the number of characters of the suffix.
const suffixLength = 4

// containerName returns the name of a container of an application
// service: project, environment, service, release and suffix (design, rule
// R3, step 1).
func containerName(target Target, release, suffix string) string {
	return strings.Join([]string{target.Namespace.Project(), target.Namespace.Environment(), target.Name, release, suffix}, "-")
}

// suffixFrom turns random bytes into the characters of a suffix. A byte
// that would favour the first characters of the alphabet is left out. It
// returns fewer characters than a suffix has when the bytes do not
// suffice.
func suffixFrom(random []byte) string {
	const fair = 256 - 256%len(suffixAlphabet)
	suffix := make([]byte, 0, suffixLength)
	for _, b := range random {
		if int(b) >= fair {
			continue
		}
		suffix = append(suffix, suffixAlphabet[int(b)%len(suffixAlphabet)])
		if len(suffix) == suffixLength {
			break
		}
	}
	return string(suffix)
}

// sameImage reports whether two image references name the same image:
// the same digest where both name one, and the same reference otherwise.
func sameImage(a, b string) bool {
	_, digestA, hasA := strings.Cut(a, "@")
	_, digestB, hasB := strings.Cut(b, "@")
	if hasA && hasB {
		return digestA == digestB
	}
	return a == b
}

// matches reports whether a container was created from the definition:
// it carries the definition hash and uses the image.
func (d Definition) matches(c engine.ContainerSummary) bool {
	return c.Labels[LabelHash] == d.Hash && sameImage(c.Image, d.Image)
}

// runs reports whether a container in the state has a process that runs
// or that the daemon is about to start again.
func runs(s engine.State) bool {
	return s == engine.StateRunning || s == engine.StateRestarting
}
