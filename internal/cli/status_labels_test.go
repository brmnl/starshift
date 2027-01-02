package cli

import (
	"strings"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/config"
	"github.com/brmnl/starshift/internal/deploy"
	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/state"
)

// inheriting marks the last container of a service of the sight as one
// that inherited the labels from its image. A container with the label of
// a run is not seen among the containers of its service, as the survey of
// a server lists it.
func (b *sightBuilder) inheriting(service string, current bool, labels ...string) *sightBuilder {
	at := len(b.s.survey.Services) - 1
	held := &b.s.survey.Services[at]
	last := len(held.Containers) - 1
	c := held.Containers[last].ContainerSummary
	for _, name := range labels {
		c.Labels[name] = "inherited"
		if name == deploy.LabelRun {
			held.Containers = held.Containers[:last]
			b.s.survey.Tasks = append(b.s.survey.Tasks, c)
		}
	}
	b.s.labelled = append(b.s.labelled, deploy.Inherited{ContainerSummary: c, Labels: labels, Service: service, Stateful: held.Stateful, Current: current})
	return b
}

// The problem of a container with an inherited label names the container,
// the labels and the image, and the repair of its row: only commands that
// exist, the Docker commands where starshift does not see the container
// as that of its service, and for a stateful service that its volumes
// stay. The problem "no container" of the service points to it.
//
// Spec: OPR-004, SEC-022
func TestStatus_InheritedLabels(t *testing.T) {
	t.Parallel()
	const component = "dev.starshift.component"
	web := func(labels ...string) func() *sightBuilder {
		return func() *sightBuilder {
			return newSight("web1").records(statusP+":succeeded").service("web", state.WantedRunning, statusP, false, runningOf(statusP)).inheriting("web", true, labels...)
		}
	}
	db := func(labels ...string) func() *sightBuilder {
		return func() *sightBuilder {
			b := newSight("web1").records(statusP + ":succeeded")
			b.stateful(state.Stateful{Wanted: state.WantedRunning}, heldContainer{role: deploy.RoleCurrent, state: engine.StateRunning, health: engine.HealthHealthy})
			return b.inheriting("db", true, labels...)
		}
	}
	const (
		webDocker = "on the server web1, run docker container stop -t 12 myapp-default-web-b and docker container rm myapp-default-web-b, which remove only this container and keep its volumes"
		down      = ". The service is down from the stop of the container to the end of the deployment"
		build     = "build the image without the label, also in its base image; then "
		buildBoth = "build the image without the labels, also in its base image; then "
		dbAgain   = "; then starshift remove --services db --servers web1, which deletes the record of the service and keeps its volumes; then starshift deploy, which mounts the same volumes"
	)
	generated := strings.Repeat("0123456789abcdef", 4)
	nameVolume := "add the entry {source: " + generated + ", target: \"/var/lib/data\", external: true} to the volumes of the service db in the configuration, because the container keeps data in this volume and no entry names it: without the entry, the new container starts with an empty volume at that path; then "
	dbDocker := strings.ReplaceAll(strings.Replace(webDocker, "-t 12", "-t 30", 1), "-web-", "-db-")
	tests := []struct {
		name     string
		sight    func() *sightBuilder
		problems string
		next     string
	}{
		{name: "application_run", sight: web(deploy.LabelRun), problems: "no container@web1/web drift@web1/web inherited label@web1/web", next: build + webDocker + "; then starshift deploy" + down},
		{name: "application_run_and_task", sight: web(deploy.LabelRun, deploy.LabelTask), problems: "no container@web1/web drift@web1/web inherited label@web1/web", next: buildBoth + "starshift remove --services web --servers web1; then starshift deploy" + down},
		{name: "application_run_and_task_with_a_route", problems: "no container@web1/web drift@web1/web inherited label@web1/web", next: buildBoth + webDocker + "; then starshift deploy" + down + "; its routes answer with the status 502 until then", sight: func() *sightBuilder {
			b := web(deploy.LabelRun, deploy.LabelTask)()
			b.s.history.Records[0].Services["web"] = state.ReleaseService{Routes: []byte(`[{"host":"example.com"}]`)}
			return b
		}},
		{name: "application_other", sight: web(component), problems: "inherited label@web1/web", next: build + "starshift deploy"},
		{name: "stateful_run", sight: db(deploy.LabelRun), problems: "no container@web1/db drift@web1/db inherited label@web1/db", next: build + strings.ReplaceAll(strings.Replace(webDocker, "-t 12", "-t 30", 1), "-web-", "-db-") +
			"; then starshift remove --services db --servers web1, which deletes the record of the service and keeps its volumes; then starshift deploy, which mounts the same volumes" + down},
		{name: "stateful_other", sight: db(component), problems: "inherited label@web1/db", next: build +
			"starshift remove --services db --servers web1, which deletes the record of the service and keeps its volumes; then starshift deploy, which mounts the same volumes" + down},
		{name: "stateful_other_with_an_anonymous_volume", problems: "inherited label@web1/db", next: build + nameVolume + dbDocker + dbAgain + down, sight: func() *sightBuilder {
			b := db(component)()
			b.s.labelled[0].Unnamed = []engine.Mount{{Type: engine.MountVolume, Source: generated, Target: "/var/lib/data"}}
			return b
		}},
		{name: "stateful_run_with_an_anonymous_volume", problems: "no container@web1/db drift@web1/db inherited label@web1/db", next: build + nameVolume + dbDocker + dbAgain + down, sight: func() *sightBuilder {
			b := db(deploy.LabelRun)()
			b.s.labelled[0].Unnamed = []engine.Mount{{Type: engine.MountVolume, Source: generated, Target: "/var/lib/data"}}
			return b
		}},
		{name: "stateful_that_is_not_placed_with_an_anonymous_volume", problems: "inherited label@web1/old", next: strings.ReplaceAll(dbDocker, "-db-", "-old-") + "; then starshift remove --services old --servers web1. The configuration does not place the service on this server; its volume " + generated + " stays on the server, and no configuration names it", sight: func() *sightBuilder {
			b := newSight("web1").records(statusP+":succeeded").service("old", state.WantedRunning, statusP, false, runningOf(statusP)).inheriting("old", true, component)
			b.s.labelled[0].Unnamed = []engine.Mount{{Type: engine.MountVolume, Source: generated, Target: "/var/lib/data"}}
			return b
		}},
		{name: "not_current", problems: "inherited label@web1/web", next: build + "on the server web1, run docker container stop -t 12 myapp-default-web-c and docker container rm myapp-default-web-c, which remove only this container and keep its volumes", sight: func() *sightBuilder {
			b := newSight("web1").records(statusP+":succeeded").service("web", state.WantedRunning, statusP, false, runningOf(statusP), heldContainer{release: statusP, role: deploy.RoleLeftover, state: engine.StateRunning})
			return b.inheriting("web", false, deploy.LabelRun)
		}},
		{name: "service_that_is_not_placed", problems: "inherited label@web1/old", next: "starshift remove --services old --servers web1. The configuration does not place the service on this server", sight: func() *sightBuilder {
			return newSight("web1").records(statusP+":succeeded").service("old", state.WantedRunning, statusP, false, runningOf(statusP)).inheriting("old", true, component)
		}},
		{name: "stop_timeout_of_the_container", problems: "no container@web1/web drift@web1/web inherited label@web1/web", next: build + strings.Replace(webDocker, "-t 12 ", "", 1) + "; then starshift deploy" + down, sight: func() *sightBuilder {
			b := web(deploy.LabelRun)()
			c := b.s.inspected[b.s.labelled[0].ID]
			c.StopTimeout = 45 * time.Second
			b.s.inspected[c.ID] = c
			return b
		}},
		{name: "name_that_is_none", problems: "no container@web1/web drift@web1/web inherited label@web1/web", next: build + strings.ReplaceAll(webDocker, "myapp-default-web-b", strings.Repeat("b", 64)) + "; then starshift deploy" + down, sight: func() *sightBuilder {
			b := web(deploy.LabelRun)()
			b.s.labelled[0].Name = "web; reboot"
			return b
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			s := test.sight().s
			view := &statusView{project: "myapp", environment: "default", inventory: statusInventory(), shown: shownServices{all: true}, document: stopTimeoutOfWeb()}
			problems := view.problems([]statusServer{view.server(s)})
			if got := kindsOf(problems); got != test.problems {
				t.Fatalf("problems: got %q, want %q", got, test.problems)
			}
			last := problems[len(problems)-1]
			if last.Next != test.next {
				t.Errorf("repair:\n got %q\nwant %q", last.Next, test.next)
			}
			found := s.labelled[0]
			for _, word := range append([]string{shortID(found.ID), statusImage}, found.Labels...) {
				if !strings.Contains(last.Observed, word) {
					t.Errorf("what was observed: got %q, want %q in it", last.Observed, word)
				}
			}
			for _, problem := range problems {
				if strings.Contains(problem.Next, "service start") || strings.Contains(problem.Next, "--force") || strings.Contains(problem.Next, "--volumes") {
					t.Errorf("next action of %s: got %q, want no start of the service and no option that forces or removes volumes", problem.Kind, problem.Next)
				}
			}
		})
	}
}

// stopTimeoutOfWeb returns a configuration in which web has the stop
// timeout 12s and db none.
func stopTimeoutOfWeb() *config.Node {
	holder := func(key string, value *config.Node) *config.Node {
		return &config.Node{Kind: config.KindMap, Entries: []config.Entry{{Key: key, Value: value}}}
	}
	return holder("services", holder("web", holder("stop_timeout", &config.Node{Kind: config.KindScalar, Text: "12s"})))
}
