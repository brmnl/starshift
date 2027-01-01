package deploy

import (
	"context"
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/engine/fault"
	"github.com/brmnl/starshift/internal/ingress"
	"github.com/brmnl/starshift/internal/state"
)

// The fault-injection scenarios of the procedure of a service with a
// route (design, sections 5.1 and 5.7; docs/design/ingress.md, section
// 5). Each runs the procedure without an interruption, then with an
// interruption at every step boundary, each followed by the checks of
// the invariants, by a second run and by the comparison of the final
// states: a late or lost answer and a dead process at the rename of the
// pointer file, at the request "load", at the request "idle" and at the
// retirement are among them.
//
// On every pull request the first deployment and the traffic switch run
// with the death of the process after each boundary that changes the
// server, and the traffic switch with a lost and a late answer, and a
// change of the routes with the death of the process, at the boundaries
// of the switch itself. With the flag -full every kind is applied at
// every boundary.
//
// Spec: ING-018, ING-030, ING-032, ING-033, REL-032, STA-020
func TestScenario_Routed(t *testing.T) {
	changes := func(call fault.Call) bool { return call.Changes }
	// The boundaries of the switch itself: the writes of the pointer file,
	// of live.caddy and of the marker, every process that is started in
	// the ingress container, and the retirement of the former container.
	switching := func(call fault.Call) bool {
		switch {
		case strings.HasPrefix(call.Path, ingress.UpstreamsDir+"/"), call.Path == state.LiveFile, call.Path == state.ActivationFile:
			return call.Changes
		}
		return call.Op == "ExecStart" || call.Op == "ContainerKill" || call.Op == "ContainerRemove"
	}
	tests := []struct {
		name      string
		setup     func(w *world)
		procedure func(ctx context.Context, w *world, s *Server) (Outcome, error)
		kinds     []fault.Kind
		only      func(fault.Call) bool
	}{
		{name: "first deployment", setup: func(*world) {}, procedure: deployRouted, kinds: sample(), only: changes},
		{name: "traffic switch, death of the process", setup: servingRouted, procedure: deployRouted, kinds: sample(), only: changes},
		{name: "traffic switch, lost and late answers", setup: servingRouted, procedure: deployRouted, kinds: []fault.Kind{fault.LostAfter, fault.LostBefore, fault.Late}, only: switching},
		{name: "changed routes", setup: servingRouted, procedure: func(ctx context.Context, w *world, s *Server) (Outcome, error) {
			return s.Deploy(ctx, w.routed(routedDefinition(oldRelease, oldImage, oldHash, routeHost, "www.shop.example.com")))
		}, kinds: sample(), only: switching},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := scenarioIn(newRoutedWorld, tt.setup, tt.procedure)
			s.Only = tt.only
			steps := explore(t, s, tt.kinds)
			t.Logf("boundaries of the run without an interruption: %s", steps)
		})
	}
}
