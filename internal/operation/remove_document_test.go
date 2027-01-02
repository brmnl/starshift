package operation

import (
	"slices"
	"testing"

	"github.com/brmnl/starshift/internal/removal"
)

// The hook entries of a removal receive the services of the objects that
// its plan deletes, each once and in ascending order, and none of a
// service whose objects all stay or of a removal without a plan.
//
// Spec: HKS-007
func TestRemoveResult_ActsOn(t *testing.T) {
	plan := removal.Plan{Servers: []removal.Server{
		{Name: "web1", Removed: []removal.Object{{Service: "worker"}, {Service: "web"}, {Name: "shop-default-default"}}, Kept: []removal.Kept{{Object: removal.Object{Service: "db"}}}},
		{Name: "web2", Removed: []removal.Object{{Service: "web"}}},
	}}
	if got, want := (RemoveResult{Removal: &plan}).ActsOn(), []string{"web", "worker"}; !slices.Equal(got, want) {
		t.Errorf("services: got %q, want %q", got, want)
	}
	if got := (RemoveResult{}).ActsOn(); len(got) != 0 {
		t.Errorf("services without a plan: got %q, want none", got)
	}
}
