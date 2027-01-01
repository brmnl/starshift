package deploy

import (
	"strings"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/script/scripttest"
	"github.com/brmnl/starshift/internal/state"
)

// roles returns the containers of a surveyed service, each with its role
// and its state, in the order of the survey.
func roles(s Surveyed) string {
	var all []string
	for _, c := range s.Containers {
		all = append(all, string(c.Role)+":"+string(c.State))
	}
	return strings.Join(all, " ")
}

// A survey states the role of every container of the project and
// environment from the labels and the records alone: the container that
// the record of a service names is current, also when it does not run,
// every other container of a recorded service is a leftover, or the
// successor of the operation that holds the lock, a container with the
// label of a run is a task container, and a container of a service
// without a record is not accounted for. It changes nothing.
//
// Spec: OPR-003, OPR-010, OPR-014
func TestSurvey(t *testing.T) {
	t.Parallel()
	scripttest.Require(t)
	tests := []struct {
		name   string
		setup  func(w *world)
		holder string
		// want is the one service of the tests as the survey states it:
		// whether it has a record, what is wanted, and its containers.
		recorded bool
		wanted   string
		want     string
	}{
		{name: "serving", setup: serving, recorded: true, wanted: state.WantedRunning, want: "current:running"},
		{name: "leftover_of_a_run_that_died", setup: diedBeforeCurrent, recorded: true, wanted: state.WantedRunning, want: "current:running leftover:running leftover:created"},
		{name: "successor_of_the_holder", setup: diedBeforeCurrent, holder: operationOf(0), recorded: true, wanted: state.WantedRunning, want: "current:running successor:running successor:created"},
		{name: "being_replaced", setup: diedAfterMark, recorded: true, wanted: state.WantedRunning, want: "leftover:running leftover:running"},
		{name: "stopped_on_purpose", setup: keptStopped, recorded: true, wanted: state.WantedStopped, want: "current:exited"},
		{name: "removal_that_did_not_end", setup: removalInterrupted, recorded: true, wanted: state.WantedRemoved, want: "leftover:running"},
		{name: "container_without_a_record", setup: func(w *world) { w.container(oldDefinition(), true) }, want: "unaccounted:running"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			test.setup(w)
			before := w.containers()
			survey, err := w.direct(1).Survey(t.Context(), w.namespace, test.holder)
			if err != nil {
				t.Fatalf("Survey: got %v, want no error", err)
			}
			service, found := survey.Service(serviceName)
			if !found || len(survey.Services) != 1 {
				t.Fatalf("services of the survey: got %v, want the service %s alone", survey.Services, serviceName)
			}
			if service.Recorded() != test.recorded || service.Wanted() != test.wanted || roles(service) != test.want {
				t.Errorf("service: got recorded %t, wanted %q and the containers %q, want %t, %q and %q", service.Recorded(), service.Wanted(), roles(service), test.recorded, test.wanted, test.want)
			}
			if _, current := service.Current(); current != strings.Contains(test.want, "current") {
				t.Errorf("current container: got %t, want %t", current, strings.Contains(test.want, "current"))
			}
			if got, want := len(service.Leftovers()), strings.Count(test.want, "leftover"); got != want {
				t.Errorf("leftovers: got %d, want %d", got, want)
			}
			if after := w.containers(); len(after) != len(before) {
				t.Errorf("containers after the survey: got %d, want the %d of before", len(after), len(before))
			}
		})
	}
}

// A survey lists the task containers and the containers without the label
// of a service apart from the services, reports a record that cannot be
// parsed with its error, and lists the kept log tails, the newest first.
//
// Spec: OPR-002, OPR-005, OPR-014
func TestSurvey_OtherObjects(t *testing.T) {
	t.Parallel()
	scripttest.Require(t)
	w := newWorld(t)
	serving(w)
	ctx := t.Context()
	labels := map[string]string{LabelProject: project, LabelEnvironment: environment}
	task := map[string]string{LabelProject: project, LabelEnvironment: environment, LabelService: serviceName, LabelTask: "report", LabelRun: "0123456789ab"}
	for name, carried := range map[string]map[string]string{"by-hand": labels, "task": task} {
		if _, err := w.server.ContainerCreate(ctx, engine.ContainerSpec{Name: name, Image: plainImage, Labels: carried}); err != nil {
			t.Fatalf("ContainerCreate(%s): got %v, want no error", name, err)
		}
	}
	other, err := w.namespace.ServiceFile("broken")
	if err != nil {
		t.Fatalf("ServiceFile: got %v, want no error", err)
	}
	w.server.Files().WriteFile(t, other, []byte("{no record"))
	older := time.Date(2026, time.December, 28, 9, 0, 0, 0, time.UTC)
	var files []string
	for _, at := range []time.Time{older, older.Add(time.Hour)} {
		file, err := w.namespace.LogFile(at, serviceName, strings.Repeat("ab", 6))
		if err != nil {
			t.Fatalf("LogFile: got %v, want no error", err)
		}
		w.server.Files().WriteFile(t, file, []byte("a line\n"))
		files = append(files, file)
	}

	survey, err := w.direct(1).Survey(ctx, w.namespace, "")
	if err != nil {
		t.Fatalf("Survey: got %v, want no error", err)
	}
	if len(survey.Tasks) != 1 || survey.Tasks[0].Name != "task" || len(survey.Unaccounted) != 1 || survey.Unaccounted[0].Name != "by-hand" {
		t.Errorf("other containers: got the tasks %v and the containers without a service %v, want one of each", survey.Tasks, survey.Unaccounted)
	}
	broken, found := survey.Service("broken")
	if !found || broken.Recorded() || broken.Unreadable == nil || broken.File != other {
		t.Errorf("record that cannot be parsed: got %+v, want the service with the error of its record", broken)
	}
	if service, _ := survey.Service(serviceName); roles(service) != "current:running" {
		t.Errorf("containers of %s: got %q, want its current container alone", serviceName, roles(service))
	}
	if len(survey.Tails) != 2 || survey.Tails[0].File != files[1] || survey.Tails[1].File != files[0] || survey.Tails[0].Service != serviceName || !survey.Tails[1].Time.Equal(older) {
		t.Errorf("kept log tails: got %+v, want %q before %q", survey.Tails, files[1], files[0])
	}
}
