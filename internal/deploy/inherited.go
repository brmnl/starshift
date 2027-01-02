package deploy

import (
	"context"
	"errors"
	"slices"
	"strings"

	rendered "github.com/brmnl/starshift/internal/definition"
	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/state"
)

// Inherited is a container of a project and environment that carries
// reserved labels which do not apply to it and which come from its image
// (docs/spec/14-operations.md, OPR-004). This version refuses such an
// image (docs/spec/16-security.md, SEC-022); an earlier one did not.
type Inherited struct {
	engine.ContainerSummary
	// Labels holds the names of the inherited labels, in ascending order.
	Labels []string
	// Service is the service that the container belongs to by its label or
	// by the record that names it, or empty. Stateful states that the
	// service is a stateful one.
	Service  string
	Stateful bool
	// Current states that the container is the current container of the
	// service, or that it is not known which container is.
	Current bool
	// Unnamed holds, for a current container of a stateful service, the
	// mounts of anonymous volumes: what the image declares as a volume and
	// no entry of the definition covers. The data in them belongs to the
	// container, and the removal of the container by starshift deletes it
	// (docs/spec/09-stateful-services-and-storage.md, DAT-029).
	Unnamed []engine.Mount
}

// InheritedLabels returns the containers of a survey with inherited
// reserved labels, in the order of the survey. It takes no lock and
// changes nothing. A container that a record or the route of a service
// names as current has the labels of that service, whatever its image
// says; of any other container, a label is inherited where its image
// carries the same label with the same value. The images are asked for
// once each, and only for containers with a label that an image could have
// given them. holder is the operation that holds the lock, whose
// containers are not reported.
//
// The error is that of an image or a volume that could not be looked at. An image that
// the server does not hold any more says nothing about its containers.
func (s *Server) InheritedLabels(ctx context.Context, namespace state.Namespace, survey Survey, holder string) ([]Inherited, error) {
	var all []engine.ContainerSummary
	for _, service := range survey.Services {
		for _, c := range service.Containers {
			all = append(all, c.ContainerSummary)
		}
	}
	all = slices.Concat(all, survey.Tasks, survey.Unaccounted)

	// The ingress is read only where a container that no record names has
	// a label in question.
	var ingress Forwarding
	undecided := false
	if slices.ContainsFunc(all, func(c engine.ContainerSummary) bool {
		return ingress.CurrentOf(namespace, survey, c) == "" && len(foreign(survey, c)) > 0
	}) {
		read, err := s.Forwarding(ctx, namespace)
		if err == nil {
			ingress = read
		}
		undecided = err != nil || ingress.Undecided(survey) != ""
	}

	var found []Inherited
	images := map[string]map[string]string{}
	for _, c := range all {
		if holder != "" && c.Labels[LabelOperation] == holder {
			continue
		}
		if name := ingress.CurrentOf(namespace, survey, c); name != "" {
			service, _ := survey.Service(name)
			if labels := notApplying(kindOf(service.Stateful), c); len(labels) > 0 {
				entry := Inherited{ContainerSummary: c, Labels: labels, Service: name, Stateful: service.Stateful, Current: true}
				if err := s.unnamed(ctx, &entry); err != nil {
					return found, err
				}
				found = append(found, entry)
			}
			continue
		}
		candidates := foreign(survey, c)
		if len(candidates) == 0 {
			continue
		}
		carried, asked := images[c.Image]
		if !asked {
			image, _, err := s.ImageHeld(ctx, c.Image)
			if err != nil {
				return found, err
			}
			carried = image.Labels
			images[c.Image] = carried
		}
		labels := slices.DeleteFunc(candidates, func(name string) bool {
			value, carries := carried[name]
			return !carries || value != c.Labels[name]
		})
		if len(labels) == 0 {
			continue
		}
		entry := Inherited{ContainerSummary: c, Labels: labels}
		if name := c.Labels[LabelService]; state.ValidName(name) {
			service, _ := survey.Service(name)
			entry.Service, entry.Stateful, entry.Current = name, service.Stateful, undecided
			if err := s.unnamed(ctx, &entry); err != nil {
				return found, err
			}
		}
		found = append(found, entry)
	}
	return found, nil
}

// unnamed notes the anonymous volumes of a current container of a stateful
// service. The volume that holds the secret files of a service with a
// read-only root filesystem is none of them: every container gets its own.
func (s *Server) unnamed(ctx context.Context, c *Inherited) error {
	if !c.Stateful || !c.Current {
		return nil
	}
	for _, mount := range c.Mounts {
		if mount.Type != engine.MountVolume || mount.Source == "" || mount.Target == rendered.SecretsFolder {
			continue
		}
		requestCtx, cancel := s.Clock.WithTimeout(ctx, requestTimeout)
		volume, err := s.Engine.VolumeInspect(requestCtx, mount.Source)
		cancel()
		var absent *engine.NotFoundError
		switch {
		case errors.As(err, &absent):
			continue
		case lostServer(err):
			return &UnknownError{Server: s.Name, Step: stepObserve, Cause: err}
		case err != nil:
			return s.observation(err)
		}
		if _, anonymous := volume.Labels[labelAnonymous]; anonymous {
			c.Unnamed = append(c.Unnamed, mount)
		}
	}
	return nil
}

// labelAnonymous is the label that the engine sets on an anonymous volume.
const labelAnonymous = "com.docker.volume.anonymous"

// kindOf returns the kind of the container of a service.
func kindOf(stateful bool) ContainerKind {
	if stateful {
		return StatefulContainer
	}
	return ApplicationContainer
}

// foreign returns the reserved labels of a container that no record names
// which its image could have given it. The labels that every container of
// a project carries are none of them. A container with the label of a run
// is a task container or has inherited that label, so each of its other
// labels is in question.
func foreign(survey Survey, c engine.ContainerSummary) []string {
	if _, run := c.Labels[LabelRun]; !run {
		service, _ := survey.Service(c.Labels[LabelService])
		return notApplying(kindOf(service.Stateful), c)
	}
	return notApplying(StatefulContainer, c)
}

// notApplying returns the reserved labels of a container that do not apply
// to a container of the kind, in ascending order.
func notApplying(kind ContainerKind, c engine.ContainerSummary) []string {
	var labels []string
	for name := range c.Labels {
		if strings.HasPrefix(name, reservedLabels) && !slices.Contains(kind.applies(), name) {
			labels = append(labels, name)
		}
	}
	slices.Sort(labels)
	return labels
}
