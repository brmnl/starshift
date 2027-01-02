package deploy

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/engine/model"
	"github.com/brmnl/starshift/internal/script/scripttest"
	"github.com/brmnl/starshift/internal/state"
)

// labelledImage is an image that carries reserved labels.
const labelledImage = "registry.example.com/myapp@sha256:" + "ee01ee01ee01ee01ee01ee01ee01ee01ee01ee01ee01ee01ee01ee01ee01ee01"

// labelComponent is the label of the shared ingress objects of a server.
const labelComponent = "dev.starshift.component"

// labelled adds the image with reserved labels to the server and returns
// the definition of the service with it.
func (w *world) labelled(labels map[string]string) Definition {
	w.server.AddImage(model.Image{
		Process: model.Process{Health: engine.HealthHealthy, HealthAfter: healthyAfter, Signals: map[string]model.Reaction{engine.SignalTerminate: {After: stopsAfter}}},
		Labels:  labels,
	}, labelledImage)
	d := oldDefinition()
	d.Image = labelledImage
	return d
}

// A label is inherited when it does not apply to the current container of
// a service, whatever its image says, and for any other container when its
// image carries it with the same value. A task container, and a container
// with a label that its image does not carry, are none (case OPR-004-14).
//
// Spec: OPR-004, SEC-022
func TestInheritedLabels(t *testing.T) {
	t.Parallel()
	scripttest.Require(t)
	run := map[string]string{LabelRun: "0123456789ab"}
	both := map[string]string{LabelRun: "0123456789ab", LabelTask: "report"}
	component := map[string]string{labelComponent: "ingress", LabelProject: "another"}
	byHand := func(w *world, image string, labels map[string]string) {
		carried := map[string]string{LabelProject: project, LabelEnvironment: environment}
		for name, value := range labels {
			carried[name] = value
		}
		if _, err := w.server.ContainerCreate(w.tb.Context(), engine.ContainerSpec{Name: "by-hand", Image: image, Labels: carried}); err != nil {
			w.tb.Fatalf("ContainerCreate: got %v, want no error", err)
		}
	}
	tests := []struct {
		name   string
		setup  func(w *world)
		holder string
		// want holds each finding as "service current labels".
		want string
	}{
		{name: "no_reserved_label_in_the_image", setup: diedBeforeCurrent},
		{name: "current_with_the_label_of_a_run", want: "worker true dev.starshift.run", setup: func(w *world) {
			w.put(state.WantedRunning, oldRelease, w.container(w.labelled(run), true), false)
		}},
		{name: "current_with_the_labels_of_a_run_and_a_task", want: "worker true dev.starshift.run dev.starshift.task", setup: func(w *world) {
			w.put(state.WantedRunning, oldRelease, w.container(w.labelled(both), true), false)
		}},
		{name: "current_with_the_label_of_the_ingress", want: "worker true dev.starshift.component", setup: func(w *world) {
			w.put(state.WantedRunning, oldRelease, w.container(w.labelled(component), true), false)
		}},
		{name: "current_whose_image_is_another_one_now", want: "worker true dev.starshift.run", setup: func(w *world) {
			w.put(state.WantedRunning, oldRelease, w.container(w.labelled(run), true), false)
			w.labelled(nil)
		}},
		{name: "leftover_beside_a_current_container", want: "worker false dev.starshift.run", setup: func(w *world) {
			serving(w)
			w.container(w.labelled(run), true)
		}},
		{name: "container_of_the_holder", holder: operationOf(0), setup: func(w *world) { w.container(w.labelled(run), true) }},
		{name: "task_container", setup: func(w *world) {
			serving(w)
			byHand(w, plainImage, map[string]string{LabelService: serviceName, LabelRelease: oldRelease, LabelTask: "report", LabelRun: "0123456789ab"})
		}},
		{name: "label_that_the_image_does_not_carry", setup: func(w *world) { byHand(w, plainImage, component) }},
		{name: "label_that_the_image_carries_with_another_value", setup: func(w *world) {
			w.labelled(run)
			byHand(w, labelledImage, map[string]string{LabelRun: "ba9876543210"})
		}},
		{name: "container_without_a_service", want: " false dev.starshift.component", setup: func(w *world) {
			w.labelled(component)
			byHand(w, labelledImage, nil)
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			w := newRoutedWorld(t)
			test.setup(w)
			if got := w.inherited(test.holder); got != test.want {
				t.Errorf("containers with inherited labels: got %q, want %q", got, test.want)
			}
		})
	}
}

// inherited returns the findings of the server as "service current
// labels".
func (w *world) inherited(holder string) string {
	w.tb.Helper()
	s := w.direct(1)
	survey, err := s.Survey(w.tb.Context(), w.namespace, holder)
	if err != nil {
		w.tb.Fatalf("Survey: got %v, want no error", err)
	}
	found, err := s.InheritedLabels(w.tb.Context(), w.namespace, survey, holder)
	if err != nil {
		w.tb.Fatalf("InheritedLabels: got %v, want no error", err)
	}
	var all []string
	for _, c := range found {
		all = append(all, fmt.Sprintf("%s %t %s", c.Service, c.Current, strings.Join(c.Labels, " ")))
	}
	return strings.Join(all, ", ")
}

// The current container of a service with a route is the one that its
// pointer file names, also where its record names none.
//
// Spec: OPR-004, SEC-022
func TestInheritedLabels_ServiceWithARoute(t *testing.T) {
	t.Parallel()
	scripttest.Require(t)
	w := newRoutedWorld(t)
	w.labelled(map[string]string{labelComponent: "ingress"})
	image, err := w.server.ImageInspect(t.Context(), labelledImage)
	if err != nil || image.Labels[labelComponent] == "" {
		t.Fatalf("image of the test: got the labels %v and the error %v, want the label of the ingress", image.Labels, err)
	}
	d := routedDefinition(oldRelease, labelledImage, oldHash)
	out, err := w.direct(0).Deploy(t.Context(), w.routed(d))
	if err != nil || out.Result != state.ResultDone {
		t.Fatalf("deploy the old release: got the result %q and the error %v, want %q and no error", out.Result, err, state.ResultDone)
	}
	w.unlock()
	if got, want := w.inherited(""), "worker true dev.starshift.component"; got != want {
		t.Errorf("containers with inherited labels: got %q, want %q", got, want)
	}
}

// The finding of a stateful service names the anonymous volumes of its
// container: the data in them goes with the container when starshift
// removes it, and no later container mounts them. The managed volume is
// none of them (case OPR-004-17).
//
// Spec: OPR-004, DAT-029, DAT-039
func TestInheritedLabels_AnonymousVolumeOfAStatefulService(t *testing.T) {
	t.Parallel()
	scripttest.Require(t)
	for name, volumes := range map[string][]string{"uncovered_path": {dbData, "/var/lib/more"}, "covered_paths": {dbData}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newDatabaseWorld(t)
			w.server.AddImage(model.Image{Volumes: volumes, Labels: map[string]string{labelComponent: "ingress"}}, labelledImage)
			dbServing(renderService(t, dbConfig, dbName, labelledImage))(w)
			s := w.direct(1)
			survey, err := s.Survey(t.Context(), w.namespace, "")
			if err != nil {
				t.Fatalf("Survey: got %v, want no error", err)
			}
			found, err := s.InheritedLabels(t.Context(), w.namespace, survey, "")
			if err != nil || len(found) != 1 || !found[0].Stateful || !found[0].Current {
				t.Fatalf("InheritedLabels: got %+v and %v, want the current container of the stateful service", found, err)
			}
			var targets []string
			for _, mount := range found[0].Unnamed {
				if mount.Source == "" || mount.Source == dbVolume {
					t.Errorf("anonymous volume: got %+v, want the generated name", mount)
				}
				targets = append(targets, mount.Target)
			}
			if want := volumes[1:]; !slices.Equal(targets, want) {
				t.Errorf("paths of the anonymous volumes: got %q, want %q", targets, want)
			}
		})
	}
}
