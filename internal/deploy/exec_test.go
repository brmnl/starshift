package deploy

import (
	"testing"

	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/script/scripttest"
	"github.com/brmnl/starshift/internal/state"
)

// The state of a service follows from its record and its containers alone,
// as the table of OPR-003 states it. The read of one service agrees with
// the survey of the whole server.
//
// Spec: OPR-003, TSK-021
func TestSurveyService_State(t *testing.T) {
	t.Parallel()
	scripttest.Require(t)
	tests := []struct {
		name  string
		setup func(w *world)
		want  ServiceState
	}{
		{name: "serving", setup: serving, want: ServiceRunning},
		{name: "with_leftovers", setup: diedBeforeCurrent, want: ServiceRunning},
		{name: "being_replaced", setup: diedAfterMark, want: ServiceReplaced},
		{name: "stopped_on_purpose", setup: keptStopped, want: ServiceStopped},
		{name: "removal_that_did_not_end", setup: removalInterrupted, want: ServiceNotDeployed},
		{name: "container_without_a_record", setup: func(w *world) { w.container(oldDefinition(), true) }, want: ServiceRecordMissing},
		{name: "nothing", setup: func(*world) {}, want: ServiceNotDeployed},
		{name: "container_that_does_not_run", setup: func(w *world) {
			c := w.container(oldDefinition(), false)
			w.put(state.WantedRunning, oldRelease, c, false)
		}, want: ServiceDown},
		{name: "container_that_is_gone", setup: func(w *world) {
			c := w.container(oldDefinition(), true)
			w.put(state.WantedRunning, oldRelease, c, false)
			if err := w.server.ContainerRemove(w.tb.Context(), c.ID, engine.RemoveOptions{Force: true}); err != nil {
				w.tb.Fatalf("ContainerRemove: got %v, want no error", err)
			}
		}, want: ServiceNoContainer},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			test.setup(w)
			found, err := w.direct(1).SurveyService(t.Context(), w.target())
			if err != nil {
				t.Fatalf("SurveyService: got %v, want no error", err)
			}
			if got := found.State(true); got != test.want {
				t.Errorf("state: got %q, want %q", got, test.want)
			}
			survey, err := w.direct(1).Survey(t.Context(), w.namespace, "")
			if err != nil {
				t.Fatalf("Survey: got %v, want no error", err)
			}
			whole, _ := survey.Service(serviceName)
			if got := whole.State(true); got != test.want {
				t.Errorf("state by the survey of the server: got %q, want %q", got, test.want)
			}
		})
	}
}
