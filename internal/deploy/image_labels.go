package deploy

import (
	"slices"
	"strings"

	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/exit"
)

// ContainerKind is the kind of a container of a project, which decides
// the reserved labels that apply to it (docs/spec/00-overview.md, section
// 4.4).
type ContainerKind int

// The kinds.
const (
	// ApplicationContainer is the container of an application service.
	ApplicationContainer ContainerKind = iota + 1
	// StatefulContainer is the container of a stateful service. It belongs
	// to no release.
	StatefulContainer
	// TaskContainer is the container of a run of a task whose image
	// belongs to a release, and StatefulTaskContainer that of a run that is
	// based on a stateful service.
	TaskContainer
	StatefulTaskContainer
)

// applies returns the reserved labels that the creation of a container of
// the kind sets, each explicitly.
func (k ContainerKind) applies() []string {
	labels := []string{LabelProject, LabelEnvironment, LabelService, LabelHash, LabelOperation}
	if k == ApplicationContainer || k == TaskContainer {
		labels = append(labels, LabelRelease)
	}
	if k == TaskContainer || k == StatefulTaskContainer {
		labels = append(labels, LabelTask, LabelRun)
	}
	return labels
}

// ReservedLabels returns the labels of the reserved namespace that an
// image carries, in ascending order: those that the creation of a
// container of the kind replaces, and those that the container would
// inherit, because they do not apply to it
// (docs/spec/16-security.md, SEC-022).
func ReservedLabels(image engine.Image, kind ContainerKind) (replaced, inherited []string) {
	for name := range image.Labels {
		switch {
		case !strings.HasPrefix(name, reservedLabels):
		case slices.Contains(kind.applies(), name):
			replaced = append(replaced, name)
		default:
			inherited = append(inherited, name)
		}
	}
	slices.Sort(replaced)
	slices.Sort(inherited)
	return replaced, inherited
}

// RefusedLabels returns the refusal of an image whose reserved labels a
// container would inherit (SEC-022). A scope without a service is that of
// the containers of the ingress. A label cannot be removed from a
// container, and the absence of a label carries meaning: a container with
// the label of a run is taken for a task container, and one with the label
// of the ingress for a container of the ingress.
func RefusedLabels(scope exit.Scope, reference string, inherited []string) *exit.StructuredError {
	container := "the container of " + scope.Service
	if scope.Service == "" {
		container = "the containers of the ingress"
	}
	return &exit.StructuredError{
		Class:    exit.Refused,
		Code:     exit.ImageReservedLabels,
		Message:  "the image " + reference + " carries reserved labels that do not apply to " + container + ": " + strings.Join(inherited, ", "),
		Scope:    scope,
		Cause:    "a container inherits the labels of its image, and the namespace " + reservedLabels + " states what a container is for starshift",
		Observed: "this command created no container from the image, and no service was touched",
		Next:     []exit.Action{{Action: "build the image without labels of the namespace " + reservedLabels + ", also in its base image, and run the command again"}},
	}
}
