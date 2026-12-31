package planner

import (
	"bytes"
	"errors"
	"fmt"
	"math/rand/v2"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/exit"
)

// generated is a configuration that a random source wrote, with what a
// test needs to know of it.
type generated struct {
	text     string
	servers  []string
	services []string
	// placed holds the servers of each service, and needs the services
	// that each service needs.
	placed map[string][]string
	needs  map[string][]string
}

// generate writes a configuration with one to five servers and one to
// six services. Each service is placed on one server or more and needs
// only services of a lower rank, so that no services need each other.
func generate(random *rand.Rand) generated {
	g := generated{placed: map[string][]string{}, needs: map[string][]string{}}
	var text strings.Builder
	text.WriteString("version: 1\nproject: shop\nservers:\n")
	for i := range 1 + random.IntN(5) {
		name := fmt.Sprintf("s%d", i+1)
		g.servers = append(g.servers, name)
		fmt.Fprintf(&text, "  %s: {host: 203.0.113.%d}\n", name, 10+i)
	}
	count := 1 + random.IntN(6)
	rank := random.Perm(count)
	for i := range count {
		g.services = append(g.services, fmt.Sprintf("v%d", i+1))
	}
	text.WriteString("services:\n")
	for i, name := range g.services {
		for _, server := range g.servers {
			if random.IntN(2) == 0 {
				g.placed[name] = append(g.placed[name], server)
			}
		}
		if len(g.placed[name]) == 0 {
			g.placed[name] = []string{g.servers[random.IntN(len(g.servers))]}
		}
		for j, other := range g.services {
			if rank[j] < rank[i] && random.IntN(3) == 0 {
				g.needs[name] = append(g.needs[name], other)
			}
		}
		fmt.Fprintf(&text, "  %s:\n    servers: [%s]\n    command: [bin/%s]\n", name, strings.Join(g.placed[name], ", "), name)
		if random.IntN(3) == 0 {
			text.WriteString("    replacement: stop-first\n")
		}
		if len(g.needs[name]) > 0 {
			fmt.Fprintf(&text, "    needs: [%s]\n", strings.Join(g.needs[name], ", "))
		}
	}
	sizes := []string{"1", "2", "3", "34%", "50%", "100%"}
	fmt.Fprintf(&text, "deploy:\n  batch_size: %s\n  parallel_services: %t\n", sizes[random.IntN(len(sizes))], random.IntN(4) == 0)
	g.text = text.String()
	return g
}

// subset returns some of the names, or nil for all of them.
func subset(random *rand.Rand, names []string) []string {
	if random.IntN(2) == 0 {
		return nil
	}
	var some []string
	for _, name := range names {
		if random.IntN(2) == 0 {
			some = append(some, name)
		}
	}
	if len(some) == 0 {
		some = []string{names[random.IntN(len(names))]}
	}
	return some
}

// checkPlan checks what holds for every plan: every service that is
// placed on a targeted server appears exactly once there, the order of
// the services of a server respects every dependency, and so do the
// batches.
func checkPlan(t *testing.T, g generated, plan *Plan) {
	t.Helper()
	changed := map[string][]int{}
	// runs holds the services of which a container of the release runs on
	// a server already.
	runs := map[string]bool{}
	for _, server := range plan.Servers {
		var placed []string
		for _, service := range g.services {
			if slices.Contains(g.placed[service], server.Name) {
				placed = append(placed, service)
			}
		}
		var stated []string
		for _, step := range server.Steps {
			if step.Action != ActionRemove {
				stated = append(stated, step.Service)
			}
			if step.Action == ActionCreate || step.Action == ActionReplace {
				changed[step.Service] = append(changed[step.Service], server.Batch)
			}
			if step.Action == ActionUnchanged {
				runs[step.Service] = true
			}
			selected := len(plan.Services) > 0 && slices.Contains(plan.Services, step.Service)
			if (step.Place > 0) != (selected || step.Action == ActionRemove) || (step.Action == ActionNotSelected) == selected {
				t.Errorf("%s on %s: got the action %s at the place %d, want a place exactly for a selected service", step.Service, server.Name, step.Action, step.Place)
			}
			if step.Place > 0 && step.Action != ActionRemove && server.Order[step.Place-1] != step.Service {
				t.Errorf("%s on %s: got the place %d, want its place in the order %q", step.Service, server.Name, step.Place, server.Order)
			}
		}
		if !slices.Equal(stated, placed) {
			t.Errorf("services of %s: got %q, want each placed service once in the order of the configuration, %q", server.Name, stated, placed)
		}
		for at, service := range server.Order {
			for _, needed := range g.needs[service] {
				if before := slices.Index(server.Order, needed); before > at {
					t.Errorf("order of %s: got %q, want %s before %s, which needs it", server.Name, server.Order, needed, service)
				}
			}
		}
		if run, runs := plan.Run(server.Name); runs != (server.Status == StatusRollout) || (runs && !slices.Equal(run.Order, server.Order)) {
			t.Errorf("run of %s: got one %t with the order %q, want one exactly in the rollout, with the order %q", server.Name, runs, run.Order, server.Order)
		}
		if (server.Batch > 0) != (server.Status == StatusRollout) {
			t.Errorf("%s: got the status %s and the batch %d, want a batch exactly in the rollout", server.Name, server.Status, server.Batch)
		}
	}
	var inBatches []string
	for at, batch := range plan.Batches.List {
		if len(batch) == 0 || len(batch) > plan.Batches.Size {
			t.Errorf("batch %d: got %q, want one to %d servers", at+1, batch, plan.Batches.Size)
		}
		inBatches = append(inBatches, batch...)
	}
	sorted := slices.Sorted(slices.Values(inBatches))
	if len(slices.Compact(sorted)) != len(inBatches) {
		t.Errorf("batches: got %q, want each server once", plan.Batches.List)
	}
	// A service starts only after one new container of every service that
	// it needs: the first batch that changes the needed service is no
	// later than the first batch that changes the service. A needed
	// service of which a container of the release runs on a server
	// already, as a run that continues a release finds it, holds nothing
	// back.
	for service, batches := range changed {
		for _, needed := range g.needs[service] {
			if first, changes := changed[needed]; changes && !runs[needed] && slices.Min(first) > slices.Min(batches) {
				t.Errorf("batches: got %s first changed in batch %d and %s, which needs it, in batch %d, want the needed service no later", needed, slices.Min(first), service, slices.Min(batches))
			}
		}
	}
}

// The plan is deterministic, every selected service on every targeted
// server appears exactly once, and the order respects every dependency,
// for random placements, dependencies, batch sizes, limits and states of
// the servers.
//
// Spec: REL-013, REL-027, SVC-031, SVC-032
func TestPlan_Properties(t *testing.T) {
	const runs = 150
	invalid, planned := 0, 0
	for seed := range uint64(runs) {
		random := rand.New(rand.NewPCG(seed, 2026)) //nolint:gosec // The source gives the same configurations in every run of the test; nothing is kept secret with it.
		g := generate(random)
		f := load(t, g.text)
		build := func(r Request) (*Plan, error) {
			draft, err := Prepare(r)
			if err != nil {
				return nil, err
			}
			return draft.Plan(seen(draft))
		}
		check := func(name string, r Request) (*Plan, bool) {
			plan, err := build(r)
			var refused *exit.StructuredError
			if errors.As(err, &refused) && refused.Class == exit.InvalidConfiguration && refused.Code == exit.ConfigInvalid {
				// No order satisfies the placement, the dependencies and
				// the batch size.
				invalid++
				return nil, false
			}
			if err != nil {
				t.Errorf("seed %d, %s: got error %v, want a plan or a configuration error\n%s", seed, name, err, g.text)
				return nil, false
			}
			again, err := build(r)
			if err != nil || !reflect.DeepEqual(plan, again) || plan.Text() != again.Text() ||
				!bytes.Equal(indented(t, plan.Document()), indented(t, again.Document())) {
				t.Errorf("seed %d, %s: got two different plans of one request (error %v), want the same plan", seed, name, err)
			}
			checkPlan(t, g, plan)
			planned++
			if t.Failed() {
				t.Fatalf("seed %d, %s: the configuration is\n%s\nand the plan\n%s", seed, name, g.text, plan.Text())
			}
			return plan, true
		}

		first := f.request(t, nil, nil)
		plan, ok := check("first deployment", first)
		if !ok {
			continue
		}
		// The first release reaches some of the servers. A later run is
		// limited at random, and deploys the same version or a new one.
		observed := deployed(first, plan)
		for _, server := range g.servers {
			if random.IntN(3) == 0 {
				observed[server] = first.Observed[server]
			}
		}
		servers, services := subset(random, g.servers), subset(random, g.services)
		scope, err := f.inventory.Scope(servers, services)
		if err != nil {
			// The limit leaves nothing to act on.
			continue
		}
		second := f.request(t, servers, services)
		second.Scope, second.Now = scope, secondTime()
		for name := range second.Observed {
			second.Observed[name] = observed[name]
		}
		if random.IntN(2) == 0 {
			second = newVersion(second)
		}
		second.Options.Recreate = random.IntN(5) == 0
		check("later deployment", second)
	}
	if invalid == 0 || planned < runs {
		t.Errorf("random configurations: got %d plans and %d without an order of the servers, want %d plans or more and some without an order", planned, invalid, runs)
	}
}
