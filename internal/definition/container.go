package definition

import (
	"maps"
	"slices"
	"time"

	"github.com/brmnl/starshift/internal/engine"
)

// LabelHash is the label of a container that holds its definition hash
// (docs/spec/00-overview.md, section 4.4).
const LabelHash = "dev.starshift.config-hash"

// Check names the readiness check of a service without a route
// (docs/spec/08-services.md, SVC-015).
type Check string

// The readiness checks of a service without a route.
const (
	// CheckCommand is the command check: health.command is the health
	// check of the container, and the service is ready when Docker first
	// reports healthy (SVC-017).
	CheckCommand Check = "command"
	// CheckImage is the health check of the image, with its command
	// unchanged (SVC-018).
	CheckImage Check = "image"
	// CheckRunning is the running-period check: the container has run for
	// the stable period without a restart (SVC-019).
	CheckRunning Check = "running"
	// CheckHTTP is the check of a service with a route: the HTTP probe
	// from the ingress container (SVC-016), the connection check for
	// every port that a route uses (ING-031) and, where the service
	// declares health.command, the command check (SVC-017).
	CheckHTTP Check = "http"
)

// Readiness states how a new container of a definition becomes ready.
type Readiness struct {
	// Check is the readiness check that SVC-015 selects.
	Check Check
	// Timeout is the readiness timeout, counted from the start of the
	// container (SVC-020).
	Timeout time.Duration
	// StablePeriod is the period of CheckRunning, and zero for every
	// other check.
	StablePeriod time.Duration
	// Probe holds the HTTP probe of CheckHTTP, with the time between two
	// probes and the time that one probe may take. It is nil for every
	// other check.
	Probe    *Probe
	Interval time.Duration
	Limit    time.Duration
	// Command states that CheckHTTP waits for the command check as well.
	Command bool
}

// Container is the complete definition of the container of one service on
// one server: the rendered definition with its hash, and what does not
// enter the definition.
type Container struct {
	// Project, Environment and Service name the service, and Server the
	// server in the inventory.
	Project     string
	Environment string
	Service     string
	Server      string
	// Stateful is true for the container of a stateful service.
	Stateful bool
	// Release is the identifier of the release that the container is
	// created for, and Version its version. Both are empty for a stateful
	// service, which belongs to no release.
	Release string
	Version string
	// Image is the reference of the image, which names the digest of the
	// definition.
	Image string
	// Mode is how the container is replaced: state.ModeStartFirst, which
	// the configuration calls overlap, or state.ModeStopFirst. A stateful
	// service is always replaced stop-first (SVC-023).
	Mode string
	// Definition is the rendered definition, and Hash its definition
	// hash.
	Definition Definition
	Hash       string
	// Readiness is the readiness check of the container, and HealthCheck
	// the health check that it is created with. Both follow from the
	// definition and from what the request stated about the image.
	Readiness   Readiness
	HealthCheck engine.HealthCheck
	// Routes holds the routes of the service, and Drain its drain timeout
	// (docs/spec/06-ingress.md, ING-020 and ING-032). Both are empty for
	// a service without a route. They are no part of the definition.
	Routes []Route
	Drain  time.Duration
}

// Check returns the readiness check of a container of the definition, by
// the first row of SVC-015 that applies to a service without a route, and
// the health check that the container is created with. Both depend on
// what the image declares. Build fills them into the Container that it
// returns; a caller that holds a recorded definition, such as a rollback,
// computes them here.
func (d Definition) Check(image Image) (Readiness, engine.HealthCheck) {
	h := d.Health
	readiness := Readiness{Timeout: time.Duration(h.ReadinessTimeout)}
	// The settings of the health check that Docker runs. Zero leaves a
	// setting to the image or to Docker Engine.
	check := engine.HealthCheck{
		Interval:      time.Duration(h.Interval),
		Timeout:       time.Duration(h.Timeout),
		Retries:       h.Retries,
		StartPeriod:   time.Duration(h.StartPeriod),
		StartInterval: time.Duration(h.StartInterval),
	}
	switch {
	case h.HTTP != nil:
		// A service with a route: the probe is sent from the ingress
		// container, with the interval and the timeout of the probe. The
		// health check of the image is not part of it and Docker still
		// runs it; a declared command is the health check of the
		// container, as without a route (SVC-015).
		probe := *h.HTTP
		readiness.Check, readiness.Probe = CheckHTTP, &probe
		readiness.Interval, readiness.Limit = time.Duration(h.Interval), time.Duration(h.Timeout)
		if len(h.Command) == 0 {
			return readiness, engine.HealthCheck{Disable: h.Disable}
		}
		readiness.Command = true
		return readiness, engine.HealthCheck{
			Command: slices.Clone(h.Command), Shell: h.Shell, Retries: h.Retries,
			StartPeriod: time.Duration(h.StartPeriod), StartInterval: time.Duration(h.StartInterval),
		}
	case len(h.Command) > 0:
		// The command is written into the container as its health check
		// (SVC-017).
		readiness.Check = CheckCommand
		check.Command = slices.Clone(h.Command)
		check.Shell = h.Shell
		return readiness, check
	case image.HealthCheck && !h.Disable:
		// The command of the image stays. A check without a start period
		// would first run after its ordinary interval, so the container
		// gets a start period equal to its readiness timeout, with a
		// start interval of 1s unless the service sets one (SVC-018).
		readiness.Check = CheckImage
		if !image.StartPeriod && h.StartPeriod == 0 {
			check.StartPeriod = readiness.Timeout
			if h.StartInterval == 0 {
				check.StartInterval = time.Second
			}
		}
		return readiness, check
	default:
		// No health check decides the readiness (SVC-019). The one of the
		// image is turned off where the service says so.
		readiness.Check = CheckRunning
		readiness.StablePeriod = time.Duration(h.StablePeriod)
		return readiness, engine.HealthCheck{Disable: h.Disable}
	}
}

// Metadata returns the release metadata variables of the container
// (SVC-007), in the order of the requirement. The variables of the release
// are set for an application service only.
func (c Container) Metadata() []engine.Variable {
	variables := []engine.Variable{
		{Name: "STARSHIFT_PROJECT", Value: c.Project},
		{Name: "STARSHIFT_ENVIRONMENT", Value: c.Environment},
		{Name: "STARSHIFT_SERVICE", Value: c.Service},
		{Name: "STARSHIFT_SERVER", Value: c.Server},
		{Name: "STARSHIFT_IMAGE_DIGEST", Value: c.Definition.ImageDigest},
	}
	if !c.Stateful {
		variables = append(variables,
			engine.Variable{Name: "STARSHIFT_RELEASE", Value: c.Release},
			engine.Variable{Name: "STARSHIFT_VERSION", Value: c.Version},
		)
	}
	return variables
}

// Secrets returns the names of the secrets that the definition refers
// to, in its environment and as files, in ascending order and each once.
func (d Definition) Secrets() []string {
	secrets := d.Variables()
	for _, file := range d.SecretFiles {
		secrets = append(secrets, file.Secret)
	}
	return set(secrets)
}

// Variables returns the names of the secrets that the environment of the
// definition refers to, in ascending order and each once: those whose
// value must be deliverable as an environment variable (SCT-016).
func (d Definition) Variables() []string {
	var secrets []string
	for _, variable := range d.Environment {
		if variable.Secret != "" {
			secrets = append(secrets, variable.Secret)
		}
	}
	return set(secrets)
}

// Spec returns what the container is created from, without what only the
// creation knows: the name of the container and the labels of the
// namespace dev.starshift., which the procedure sets. Every field comes
// from a key of the configuration or from a default of the specification
// (SVC-003). The environment holds the release metadata variables,
// followed by the variables of the definition in the order of their
// names.
//
// It returns an *UnsupportedError for a definition whose environment
// refers to a secret: the caller of Spec delivers none. SpecWith returns
// the specification of such a definition.
func (c Container) Spec() (engine.ContainerSpec, error) {
	spec, _, err := c.spec(nil, false)
	return spec, err
}

// Secrets returns the value of a resolved secret by its name, and false
// for a secret that has no value.
type Secrets func(name string) (engine.Secret, bool)

// SpecWith returns what the container is created from, as Spec does, for
// a definition whose environment may refer to secrets: a variable that
// refers to one receives the value that secrets returns, as a secret
// (docs/spec/12-secrets.md, SCT-016). The value is that of the moment of
// the creation: the definition and a release record hold the name alone.
//
// A variable whose secret has no value is left without one, and the name
// of the secret is returned among those that are missing, in ascending
// order: such a specification describes the container, and none is
// created from it. With a nil function every secret is missing.
func (c Container) SpecWith(secrets Secrets) (spec engine.ContainerSpec, missing []string) {
	spec, missing, _ = c.spec(secrets, true)
	return spec, missing
}

// spec returns the specification of the container and the names of the
// secrets without a value. delivered states that the caller delivers
// secrets.
func (c Container) spec(secrets Secrets, delivered bool) (engine.ContainerSpec, []string, error) {
	d := c.Definition.normal()
	environment := c.Metadata()
	if !delivered && len(d.SecretFiles) > 0 {
		return engine.ContainerSpec{}, nil, &UnsupportedError{
			Service:     c.Service,
			Key:         "secrets",
			Requirement: "SCT-018: a secret delivered as a file",
		}
	}
	var missing []string
	for _, variable := range d.Environment {
		if variable.Secret == "" {
			environment = append(environment, engine.Variable{Name: variable.Name, Value: variable.Value})
			continue
		}
		if !delivered {
			return engine.ContainerSpec{}, nil, &UnsupportedError{
				Service:     c.Service,
				Key:         "environment." + variable.Name,
				Requirement: "SCT-016: a secret as an environment variable",
			}
		}
		var value engine.Secret
		resolved := false
		if secrets != nil {
			value, resolved = secrets(variable.Secret)
		}
		if !resolved || value == nil {
			missing = append(missing, variable.Secret)
			environment = append(environment, engine.Variable{Name: variable.Name})
			continue
		}
		environment = append(environment, engine.Variable{Name: variable.Name, Secret: value})
	}
	spec := engine.ContainerSpec{
		Image:          c.Image,
		Entrypoint:     d.Entrypoint,
		Command:        d.Command,
		WorkingDir:     d.WorkingDir,
		Environment:    environment,
		User:           d.User,
		Hostname:       d.Hostname,
		Labels:         d.Labels,
		Init:           d.Init,
		HealthCheck:    c.HealthCheck,
		RestartPolicy:  engine.RestartPolicy(d.Restart.Policy),
		RestartRetries: d.Restart.Retries,
		StopSignal:     d.Stop.Signal,
		StopTimeout:    time.Duration(d.Stop.Timeout),
		Resources: engine.Resources{
			Memory:    d.Resources.Memory,
			NanoCPUs:  d.Resources.NanoCPUs,
			PidsLimit: d.Resources.PidsLimit,
		},
		Security: engine.Security{
			NoNewPrivileges: d.Safety.NoNewPrivileges,
			CapDrop:         d.Safety.CapDrop,
			CapAdd:          d.Safety.CapAdd,
			ReadOnly:        d.Safety.ReadOnly,
			Privileged:      d.Safety.Privileged,
			PIDMode:         d.Safety.PID,
		},
	}
	spec.HealthCheck.Command = slices.Clone(c.HealthCheck.Command)
	// With the driver engine-default starshift sets no logging
	// configuration, and the default of Docker Engine applies (SVC-035).
	if d.Logging.Driver != DriverEngineDefault {
		spec.Logging = engine.Logging{Driver: d.Logging.Driver, Options: maps.Clone(d.Logging.Options)}
	}
	for _, network := range d.Networks {
		spec.Networks = append(spec.Networks, engine.Attachment{
			Network:         network.Name,
			Aliases:         network.Aliases,
			GatewayPriority: network.GatewayPriority,
		})
	}
	for _, mount := range d.Mounts {
		spec.Mounts = append(spec.Mounts, engine.Mount{
			Type:     engine.MountType(mount.Type),
			Source:   mount.Source,
			Target:   mount.Target,
			ReadOnly: mount.ReadOnly,
			Size:     mount.Size,
		})
	}
	return spec, set(missing), nil
}

// Comparison is the result of the comparison of an observed container
// with a definition (docs/spec/04-deployment-and-releases.md, REL-002;
// docs/design/design.md, section 5.1, step 3).
type Comparison struct {
	// ImageDiffers is true when the container was not created from the
	// image digest of the definition.
	ImageDiffers bool
	// DefinitionDiffers is true when the container was not created from
	// the definition: its definition hash is another one, is missing or
	// cannot be read.
	DefinitionDiffers bool
	// OtherVersion is true when the definition hash of the container is
	// of a later scheme than this version knows: the container was
	// rendered by another version of starshift. DefinitionDiffers is true
	// as well, so that a deployment treats the service as changed.
	OtherVersion bool
	// Recomputed is true when the definition hash of the container is of
	// an earlier scheme, and the hash of the recorded definition in the
	// scheme of this version was compared in its place.
	Recomputed bool
	// Undecided is true when the definition hash of the container is of
	// an earlier scheme and no recorded definition was given. Hashes of
	// different schemes are not compared as they are, so nothing is known
	// about the definition: DefinitionDiffers is false, and Matches is
	// false as well.
	Undecided bool
}

// Matches reports whether the container matches: it was created from the
// definition and from its image.
func (c Comparison) Matches() bool {
	return !c.ImageDiffers && !c.DefinitionDiffers && !c.Undecided
}

// Compare compares an observed container with the definition: the image
// digest that its image reference names, and the definition hash of its
// label. Nothing else of the container is looked at: the hash is never
// computed from what an inspection shows, so a change that was made to the
// container outside starshift does not make it count as changed.
//
// recorded is the definition that the container was created from, as the
// record of its release holds it, or nil. It is read only when the hash of
// the container is of an earlier scheme: its hash in the scheme of this
// version then stands in, so that a new version of starshift alone never
// makes a container count as changed.
func (c Container) Compare(observed engine.Container, recorded *Definition) Comparison {
	return comparer{scheme: Scheme, hash: Definition.Hash}.compare(c.Definition, observed, recorded)
}

// comparer compares containers with definitions in the hashing scheme of
// one version of starshift. The product compares in Scheme; a test states
// a later scheme, to show what a later version does with the hashes of
// this one.
type comparer struct {
	// scheme is the version of the scheme, and hash the definition hash
	// in it.
	scheme int
	hash   func(Definition) string
}

// compare compares an observed container with a wanted definition.
func (k comparer) compare(wanted Definition, observed engine.Container, recorded *Definition) Comparison {
	var result Comparison
	if digest, ok := Digest(observed.Image); !ok || digest != wanted.ImageDigest {
		result.ImageDiffers = true
	}
	// The wanted hash is that of the definition in the scheme of this
	// version, whatever a record or a field holds.
	held, ok := ParseHash(observed.Labels[LabelHash])
	switch {
	case !ok:
		result.DefinitionDiffers = true
	case held.Scheme > k.scheme:
		result.DefinitionDiffers, result.OtherVersion = true, true
	case held.Scheme < k.scheme && recorded == nil:
		result.Undecided = true
	case held.Scheme < k.scheme:
		result.Recomputed = true
		result.DefinitionDiffers = k.hash(*recorded) != k.hash(wanted)
	default:
		result.DefinitionDiffers = held.String() != k.hash(wanted)
	}
	return result
}
