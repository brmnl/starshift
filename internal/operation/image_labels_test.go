package operation

import (
	"slices"
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/deploy"
	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/engine/model"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/ingress"
	"github.com/brmnl/starshift/internal/output"
)

// relabelled gives the images that every server holds under the
// references these labels.
func (w *world) relabelled(labels map[string]string, references ...string) {
	w.tb.Helper()
	for _, name := range w.names {
		for _, reference := range references {
			if err := w.servers[name].ImageRemove(w.tb.Context(), reference); err != nil {
				w.tb.Fatalf("ImageRemove: got %v, want no error", err)
			}
			w.servers[name].AddImage(model.Image{Process: healthy(), StartPeriod: true, Labels: labels}, reference)
		}
	}
}

// running returns the names of the services of the project that run on a
// server, once for every container whose state is running.
func (w *world) running(name string) string {
	w.tb.Helper()
	listed, err := w.servers[name].ContainerList(w.tb.Context(), map[string]string{deploy.LabelProject: "shop"})
	if err != nil {
		w.tb.Fatalf("ContainerList: got %v, want no error", err)
	}
	var found []string
	for _, c := range listed {
		if c.State == engine.StateRunning {
			found = append(found, c.Labels[deploy.LabelService]+"@"+word(c.Labels[deploy.LabelRelease]))
		}
	}
	slices.Sort(found)
	return strings.Join(found, " ")
}

// An image that carries a reserved label which the container of a service
// would inherit is refused in the preflight phase, before a container is
// created from it on any server. The containers of the release before stay
// the only ones: without the refusal the container would be taken for a
// task container, or for a container of the ingress, and no later
// deployment would retire it.
//
// Case SEC-022-3.
//
// Spec: SEC-022
func TestDeploy_ImageWithAnInheritedLabel(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		labels map[string]string
		named  string
	}{
		{name: "label_of_a_run", labels: map[string]string{deploy.LabelRun: "0123456789ab"}, named: ": " + deploy.LabelRun},
		{
			name:   "labels_of_a_task_beside_one_that_applies",
			labels: map[string]string{deploy.LabelTask: "-", deploy.LabelRun: "0123456789ab", deploy.LabelProject: "other"},
			named:  ": " + deploy.LabelRun + ", " + deploy.LabelTask,
		},
		{name: "label_of_the_ingress", labels: map[string]string{ingress.LabelComponent: ingress.ComponentHelper}, named: ": " + ingress.LabelComponent},
		{name: "label_that_is_not_known", labels: map[string]string{"dev.starshift.later": ""}, named: ": dev.starshift.later"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t, shop)
			w.relabelled(tt.labels, imageTwo)
			w.deployed()
			before := map[string]string{}
			for _, name := range w.names {
				before[name] = w.running(name) + " | " + w.records(name)
			}
			run := w.attempt(t.Context(), 1, w.two(), plain(), nil)
			for _, name := range w.names {
				if got := w.running(name) + " | " + w.records(name); got != before[name] {
					t.Errorf("containers and records of %s:\n got %q\nwant %q", name, got, before[name])
				}
			}
			if run.result.Class != exit.Refused || len(run.result.Errors) == 0 {
				t.Fatalf("result: got the class %d with %q, want 4 and a refusal", run.result.Class, codes(run.result))
			}
			for _, failure := range run.result.Errors {
				if failure.Code != exit.ImageReservedLabels || failure.Scope.Phase != string(output.PhasePreflight) ||
					!strings.Contains(failure.Message, imageTwo) || !strings.HasSuffix(failure.Message, tt.named) {
					t.Errorf("error: got %+v, want the code %s in the preflight phase with the image and the labels %q", failure, exit.ImageReservedLabels, tt.named)
				}
			}
			for _, name := range w.names {
				if strings.Contains(run.boundaries(name), "ContainerCreate") {
					t.Errorf("boundaries of %s: got %q, want no creation", name, run.boundaries(name))
				}
			}
		})
	}
}

// An image whose reserved labels all apply to the container is deployed:
// starshift sets each of them itself. A warning names the image and the
// labels, once for the image.
//
// Case SEC-022-2.
//
// Spec: SEC-022
func TestDeploy_ImageWithReplacedLabels(t *testing.T) {
	t.Parallel()
	w := newWorld(t, shop)
	w.relabelled(map[string]string{deploy.LabelProject: "other", deploy.LabelRelease: "forged", "org.example.team": "shop"}, imageOne)
	result, events := w.deployOnce(1, w.one())
	if result.Class != exit.Success {
		t.Fatalf("result: got the class %d with %q, want 0", result.Class, codes(result))
	}
	var warnings []string
	for _, e := range events.events {
		if warning, is := e.(output.Warned); is && warning.Code == warningImageLabels {
			warnings = append(warnings, warning.Message)
		}
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], imageOne) || !strings.Contains(warnings[0], deploy.LabelProject+", "+deploy.LabelRelease+";") {
		t.Errorf("warnings: got %q, want one with the image and the two labels", warnings)
	}
	listed, err := w.servers[web1].ContainerList(t.Context(), map[string]string{deploy.LabelProject: "shop", deploy.LabelService: web})
	if err != nil || len(listed) != 1 || listed[0].Labels[deploy.LabelRelease] != releaseOne || listed[0].Labels["org.example.team"] != "shop" {
		t.Errorf("container of web: got %+v and %v, want one with the labels of the deployment and the other label of the image", listed, err)
	}
}

// The container of a stateful service belongs to no release: a label of a
// release on its image does not apply and is refused, also when the
// images of the project are in order.
//
// Spec: SEC-022
func TestDeploy_StatefulImageWithAnInheritedLabel(t *testing.T) {
	t.Parallel()
	for _, label := range []string{deploy.LabelRun, deploy.LabelRelease} {
		t.Run(label, func(t *testing.T) {
			t.Parallel()
			w := statefulWorld(t, shopStateful)
			for _, name := range w.names {
				w.servers[name].Publish(model.Image{Process: healthy(), StartPeriod: true, Labels: map[string]string{label: "x"}}, databaseOne, taggedDatabase)
			}
			run := w.attempt(t.Context(), 1, versioned(versionOne), plain(), withDatabase(taggedOne))
			if run.result.Class != exit.Refused || codes(run.result) != "image.reserved_labels/4@web1" {
				t.Fatalf("result: got the class %d with %q, want the refusal on web1", run.result.Class, codes(run.result))
			}
			if failure := run.result.Errors[0]; failure.Scope.Service != database || !strings.Contains(failure.Message, databaseOne) || !strings.HasSuffix(failure.Message, ": "+label) {
				t.Errorf("error: got %+v, want the service, its image and the label", failure)
			}
			if got := w.running(web1); got != "" {
				t.Errorf("containers of web1: got %q, want none", got)
			}
		})
	}
}

// A rollback creates containers from the image of an earlier release, and
// that image is checked in the same way.
//
// Spec: SEC-022
func TestRollback_ImageWithAnInheritedLabel(t *testing.T) {
	t.Parallel()
	w := seeded(t, shop)
	w.relabelled(map[string]string{deploy.LabelRun: "0123456789ab"}, imageOne)
	before := w.identities(web1) + " | " + w.records(web1)
	run := w.rollback(t.Context(), 1, releaseOne, plain(), func(request *RollbackRequest) { request.Plan.Images = nil })
	if run.result.Class != exit.Refused || !strings.Contains(codes(run.result), "image.reserved_labels/4@web1") {
		t.Errorf("result: got the class %d with %q, want the refusal", run.result.Class, codes(run.result))
	}
	if got := w.identities(web1) + " | " + w.records(web1); got != before {
		t.Errorf("web1 after the refusal: got %q, want nothing changed, %q", got, before)
	}
}

// A task container carries every label of a container of a service and the
// two of a run, so an image with those is usable for a run, with a
// warning. A label that does not apply to a task container is refused
// before the container is created.
//
// Spec: SEC-022
func TestTask_ReservedLabelsOfTheImage(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		label string
		class exit.Class
	}{
		{name: "label_that_applies", label: deploy.LabelRun},
		{name: "label_that_does_not_apply", label: ingress.LabelComponent, class: exit.Refused},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			w := taskWorld(t)
			before := w.running(web1)
			for _, name := range w.names {
				w.servers[name].AddImage(model.Image{
					Labels:   map[string]string{tt.label: "x"},
					Commands: map[string]model.Process{"bin/migrate": {Exit: &model.Exit{}}},
				}, imageOne)
			}
			got := w.task(t.Context(), 2, []string{web1}, "bin/migrate", plain(), nil)
			if got.result.Class != tt.class {
				t.Fatalf("result: got the class %d with %q, want %d", got.result.Class, taskCodes(got.result), tt.class)
			}
			created := strings.Contains(got.boundaries(web1), "ContainerCreate")
			if refused := tt.class == exit.Refused; created == refused || got.events.warned(warningImageLabels, web1) == refused {
				t.Errorf("run: got a creation %t with the boundaries %q, want a warning and a creation, or a refusal without them", created, got.boundaries(web1))
			}
			if tt.class == exit.Refused && (taskCodes(got.result) != "image.reserved_labels/4@web1" || !strings.Contains(got.result.Errors[0].Message, tt.label)) {
				t.Errorf("error: got %+v, want the refusal with the label", got.result.Errors[0])
			}
			if after := w.running(web1); after != before {
				t.Errorf("containers of the services: got %q, want %q", after, before)
			}
		})
	}
}
