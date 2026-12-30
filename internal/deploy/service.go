package deploy

import (
	"fmt"
	"strings"
	"time"

	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/state"
)

// The labels by which the containers of a project and environment are
// found. Their names are owned by docs/spec/00-overview.md, section 4.4.
const (
	LabelProject     = "dev.starshift.project"
	LabelEnvironment = "dev.starshift.environment"
	LabelService     = "dev.starshift.service"
	LabelRelease     = "dev.starshift.release"
	LabelHash        = "dev.starshift.config-hash"
	LabelOperation   = "dev.starshift.operation"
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
}

// Mount is one mount of a container of a service.
type Mount struct {
	engine.Mount
	// Shared states that several containers may have the mount mounted
	// for writing at the same time (docs/spec/09-stateful-services-and-storage.md,
	// DAT-026). Without it a writable volume or bind mount is exclusive
	// to one container.
	Shared bool
}

// Definition is what a container of a service is created from: the
// rendered definition of the service in one release.
type Definition struct {
	// Release is the identifier of the release.
	Release string
	// Image is the reference of the image, which names a digest.
	Image string
	// Hash is the definition hash.
	Hash string
	// Command replaces the command of the image when it is not empty.
	Command []string
	// Hostname is the host name of the container. Empty means the name
	// of the service (SVC-013).
	Hostname string
	// Labels are the labels of the user. The labels of the namespace
	// dev.starshift. are set by the procedure.
	Labels map[string]string
	// RestartPolicy is the restart policy of the container (SVC-028).
	RestartPolicy engine.RestartPolicy
	// StopSignal is the stop signal. Empty means that of the image.
	StopSignal string
	// StopTimeout is the time that the process gets after its stop
	// signal (SVC-026).
	StopTimeout time.Duration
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
	// (design, section 5.3, step 5). It is used only when its release is
	// the release of the retired container.
	Former *Definition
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

// validate checks a definition. field names it in the error.
func (d Definition) validate(field string) error {
	problem := ""
	switch {
	case !state.ValidRelease(d.Release):
		problem = "the release identifier has not its form"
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
	case d.Readiness.Check != CheckHealth && d.Readiness.Check != CheckRunning:
		problem = "the readiness check is of no known kind"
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
	labels[LabelRelease] = d.Release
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
	return engine.ContainerSpec{
		Name:          name,
		Image:         d.Image,
		Command:       append([]string(nil), d.Command...),
		Hostname:      hostname,
		Labels:        labels,
		RestartPolicy: d.RestartPolicy,
		StopSignal:    d.StopSignal,
		StopTimeout:   d.StopTimeout,
		Networks:      append([]engine.Attachment(nil), d.Networks...),
		Mounts:        mounts,
		Ports:         append([]engine.Port(nil), d.Ports...),
	}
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
