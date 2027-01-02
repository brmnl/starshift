package cli

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/brmnl/starshift/internal/deploy"
	"github.com/brmnl/starshift/internal/duration"
	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/lock"
)

// containerName is the form of a container name of Docker, and
// containerID that of an identifier. Only what has one of these forms is
// put into a command that is shown to be copied.
var (
	containerName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]+$`)
	containerID   = regexp.MustCompile(`^[0-9a-f]{12,64}$`)
)

// defaultStopTimeout is the stop timeout of a container that names none
// and whose service the configuration does not hold
// (docs/spec/08-services.md, SVC-026).
const defaultStopTimeout = 30 * time.Second

// seeInherited is the next action of a problem that exists because a
// container inherited a label.
const seeInherited = "the repair that the problem " + string(problemInheritedLabel) + " of the service names"

// inheritedProblem is a problem of the kind "inherited label": the service
// of the container, or the empty string, whether the container is its
// current one, and the texts of the problem.
type inheritedProblem struct {
	current                 bool
	service, observed, next string
}

// inheritedCurrent returns the finding of the current container of a
// service, where it inherited a label.
func (s *serverSight) inheritedCurrent(service string) (deploy.Inherited, bool) {
	at := slices.IndexFunc(s.labelled, func(c deploy.Inherited) bool { return c.Current && c.Service == service })
	if at < 0 {
		return deploy.Inherited{}, false
	}
	return s.labelled[at], true
}

// inherited returns the problems of the containers of a server that
// inherited reserved labels from their image (OPR-004).
func (v *statusView) inherited(s *serverSight) []inheritedProblem {
	var problems []inheritedProblem
	for _, c := range s.labelled {
		if (c.Service != "" && !v.shown.holds(c.Service)) || (c.Service == "" && !v.shown.all) {
			continue
		}
		carried := "the reserved label"
		if len(c.Labels) > 1 {
			carried += "s"
		}
		shown := make([]string, len(c.Labels))
		for i, name := range c.Labels {
			shown[i] = lock.Shown(name)
		}
		problems = append(problems, inheritedProblem{
			current: c.Current, service: c.Service,
			observed: "the container " + objectOf(c.Name, c.ID) + " inherited " + carried + " " + strings.Join(shown, ", ") + " from its image " + lock.Shown(c.Image),
			next:     v.repair(s, c),
		})
	}
	return problems
}

// repair returns the repair of a container that inherited labels: the
// rows of the second table of OPR-004. It names only commands that this
// version has.
func (v *statusView) repair(s *serverSight, c deploy.Inherited) string {
	label := "label"
	if len(c.Labels) > 1 {
		label += "s"
	}
	steps := []string{"build the image without the " + label + ", also in its base image"}
	byHand := "on the server " + s.server.Name + ", run " + v.dockerCommands(s, c) + ", which remove only this container and keep its volumes"
	if !c.Current {
		return strings.Join(append(steps, byHand), "; then ")
	}
	remove := "starshift remove --services " + c.Service + " --servers " + s.server.Name
	_, run := c.ContainerSummary.Labels[deploy.LabelRun]
	_, task := c.ContainerSummary.Labels[deploy.LabelTask]
	held, _ := s.survey.Service(c.Service)
	// A container with the label of a run is not seen as the container of
	// its service. The command remove takes it for a task container where
	// it also has the label of a task. A service with a route is not
	// removed by this version. And the command remove deletes an anonymous
	// volume with its container, which the Docker commands leave on the
	// server.
	if (run && (!task || s.routes(held))) || len(c.Unnamed) > 0 {
		steps = append(steps, byHand)
	}
	placed := false
	for _, service := range v.placed(s.server.Name) {
		placed = placed || service.Name == c.Service
	}
	switch {
	case !placed:
		return strings.Join(append(steps[1:], remove), "; then ") + ". The configuration does not place the service on this server" + left(c.Unnamed)
	case c.Stateful:
		if len(c.Unnamed) > 0 {
			steps = slices.Insert(steps, 1, v.nameVolumes(c))
		}
		steps = append(steps, remove+", which deletes the record of the service and keeps its volumes", "starshift deploy, which mounts the same volumes")
	case run && task && !s.routes(held):
		steps = append(steps, remove, "starshift deploy")
	default:
		steps = append(steps, "starshift deploy")
	}
	text := strings.Join(steps, "; then ")
	if run || c.Stateful {
		text += ". The service is down from the stop of the container to the end of the deployment"
		// The ingress keeps the routes, and no container is behind them.
		if s.routes(held) {
			text += "; its routes answer with the status 502 until then"
		}
	}
	return text
}

// nameVolumes returns the step that gives the anonymous volumes of a
// stateful service to its next container. No entry of the configuration
// names them, so a new container would start with an empty volume in the
// place of each. As an external volume, each is mounted again under the
// name that the engine generated.
func (v *statusView) nameVolumes(c deploy.Inherited) string {
	entries := make([]string, len(c.Unnamed))
	for i, mount := range c.Unnamed {
		entries[i] = "{source: " + lock.Shown(mount.Source) + ", target: " + strconv.Quote(mount.Target) + ", external: true}"
	}
	if len(entries) == 1 {
		return "add the entry " + entries[0] + " to the volumes of the service " + c.Service + " in the configuration, because the container keeps data in this volume and no entry names it: without the entry, the new container starts with an empty volume at that path"
	}
	return "add the entries " + strings.Join(entries, " and ") + " to the volumes of the service " + c.Service + " in the configuration, because the container keeps data in these volumes and no entry names them: without the entries, the new container starts with empty volumes at those paths"
}

// left states that the anonymous volumes of a container that is not
// created again stay on the server.
func left(unnamed []engine.Mount) string {
	if len(unnamed) == 0 {
		return ""
	}
	names := make([]string, len(unnamed))
	for i, mount := range unnamed {
		names[i] = lock.Shown(mount.Source)
	}
	if len(names) == 1 {
		return "; its volume " + names[0] + " stays on the server, and no configuration names it"
	}
	return "; its volumes " + strings.Join(names, ", ") + " stay on the server, and no configuration names them"
}

// dockerCommands returns the commands that stop and remove a container.
// The stop gives the process the stop timeout that the container was
// created with, and for a container without one, or one that was not
// inspected, the command states that of the service.
func (v *statusView) dockerCommands(s *serverSight, c deploy.Inherited) string {
	name := c.Name
	if !containerName.MatchString(name) {
		name = c.ID
		if !containerID.MatchString(name) {
			return "the Docker commands that stop and remove the container " + objectOf(c.Name, c.ID)
		}
	}
	limit := ""
	if inspected, found := s.inspected[c.ID]; !found || inspected.StopTimeout <= 0 {
		timeout := defaultStopTimeout
		if configured, err := duration.Parse(textAt(v.document, "services", c.Service, "stop_timeout")); err == nil && configured > 0 {
			timeout = configured
		}
		limit = "-t " + strconv.Itoa(int(timeout/time.Second)) + " "
	}
	return "docker container stop " + limit + name + " and docker container rm " + name
}
