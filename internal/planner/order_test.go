package planner

import (
	"errors"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/exit"
)

// Spec: SVC-031, REL-017
func TestOrdered(t *testing.T) {
	tests := []struct {
		name     string
		services []string
		needs    map[string][]string
		want     []string
		cycle    []string
	}{
		{name: "no_dependency", services: []string{"web", "worker", "api"}, want: []string{"web", "worker", "api"}},
		// SVC-031-1.
		{
			name: "needed_service_is_declared_later", services: []string{"worker", "web", "api"},
			needs: map[string][]string{"worker": {"web"}}, want: []string{"web", "worker", "api"},
		},
		{
			name: "chain", services: []string{"a", "b", "c"},
			needs: map[string][]string{"a": {"b"}, "b": {"c"}}, want: []string{"c", "b", "a"},
		},
		{
			name: "needed_service_of_another_server", services: []string{"worker", "api"},
			needs: map[string][]string{"worker": {"web"}}, want: []string{"worker", "api"},
		},
		{
			name: "services_that_need_each_other", services: []string{"web", "worker"},
			needs: map[string][]string{"web": {"worker"}, "worker": {"web"}}, cycle: []string{"web", "worker", "web"},
		},
		{name: "no_service"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, cycle := ordered(tt.services, tt.needs)
			if !slices.Equal(got, tt.want) || !slices.Equal(cycle, tt.cycle) {
				t.Errorf("ordered: got %q and the cycle %q, want %q and %q", got, cycle, tt.want, tt.cycle)
			}
		})
	}
}

// Spec: REL-018, SVC-031
func TestStaged(t *testing.T) {
	needs := map[string][]string{"worker": {"web"}, "mailer": {"worker", "api"}}
	order, _ := ordered([]string{"worker", "web", "api", "mailer", "cron"}, needs)
	want := [][]string{{"web", "api", "cron"}, {"worker"}, {"mailer"}}
	if got := staged(order, needs); !reflect.DeepEqual(got, want) {
		t.Errorf("staged: got %q, want %q", got, want)
	}
}

// Spec: REL-010
func TestPace_Size(t *testing.T) {
	tests := []struct {
		configured string
		servers    int
		want       int
		invalid    bool
	}{
		{configured: "100%", servers: 3, want: 3},
		// REL-010-1.
		{configured: "25%", servers: 10, want: 2},
		// REL-010-2.
		{configured: "10%", servers: 3, want: 1},
		{configured: "50%", servers: 5, want: 2},
		{configured: "1%", servers: 1, want: 1},
		{configured: "3", servers: 4, want: 3},
		{configured: "1", servers: 4, want: 1},
		// An integer above the number of servers means one batch.
		{configured: "8", servers: 4, want: 4},
		{configured: "100%", servers: 0, want: 1},
		{configured: "150%", servers: 4, invalid: true},
		{configured: "0", servers: 4, invalid: true},
		{configured: "0%", servers: 4, invalid: true},
		{configured: "half", servers: 4, invalid: true},
		{configured: "", servers: 4, invalid: true},
	}
	for _, tt := range tests {
		t.Run(tt.configured+"_of_"+string(rune('0'+tt.servers%10)), func(t *testing.T) {
			got, err := pace{configured: tt.configured}.size(tt.servers)
			if (err != nil) != tt.invalid || got != tt.want {
				t.Errorf("size(%d) of %q: got %d and error %v, want %d and an error %t", tt.servers, tt.configured, got, err, tt.want, tt.invalid)
			}
		})
	}
}

// The batches of ten servers at 25% hold 2 servers each (REL-010-1), and
// a batch is closed early when the next group does not fit.
//
// Spec: REL-010, REL-027
func TestBatches(t *testing.T) {
	single := func(names ...string) [][]string {
		var units [][]string
		for _, name := range names {
			units = append(units, []string{name})
		}
		return units
	}
	tests := []struct {
		name  string
		units [][]string
		size  int
		want  [][]string
	}{
		{
			name: "ten_servers_in_batches_of_two", size: 2,
			units: single("s1", "s2", "s3", "s4", "s5", "s6", "s7", "s8", "s9", "s10"),
			want:  [][]string{{"s1", "s2"}, {"s3", "s4"}, {"s5", "s6"}, {"s7", "s8"}, {"s9", "s10"}},
		},
		// REL-027-1.
		{name: "four_servers_in_batches_of_three", size: 3, units: single("s1", "s2", "s3", "s4"), want: [][]string{{"s1", "s2", "s3"}, {"s4"}}},
		{name: "one_batch", size: 4, units: single("s1", "s2", "s3"), want: [][]string{{"s1", "s2", "s3"}}},
		{
			name: "group_that_does_not_fit_closes_the_batch", size: 3,
			units: [][]string{{"s1"}, {"s2"}, {"s3", "s4"}, {"s5"}},
			want:  [][]string{{"s1", "s2"}, {"s3", "s4", "s5"}},
		},
		{name: "no_server", size: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := batches(tt.units, tt.size); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("batches: got %q, want %q", got, tt.want)
			}
		})
	}
}

// The order of the servers follows the dependencies between their
// services, and the order of the inventory where they leave it open.
//
// Spec: REL-027, SVC-032
func TestWork_Units(t *testing.T) {
	tests := []struct {
		name string
		work work
		want [][]string
	}{
		{
			// REL-027-3.
			name: "no_dependency",
			work: work{servers: []string{"jobs1", "app1"}, services: map[string][]string{"jobs1": {"worker"}, "app1": {"web"}}},
			want: [][]string{{"jobs1"}, {"app1"}},
		},
		{
			// REL-027-2.
			name: "needed_service_on_a_later_server",
			work: work{
				servers:  []string{"jobs1", "app1"},
				services: map[string][]string{"jobs1": {"worker"}, "app1": {"web"}},
				needs:    map[string][]string{"worker": {"web"}},
			},
			want: [][]string{{"app1"}, {"jobs1"}},
		},
		{
			// SVC-032-1: one server that runs web comes before the server
			// of worker; the other one keeps its place in the inventory.
			name: "needed_service_on_two_servers",
			work: work{
				servers:  []string{"jobs1", "app1", "app2"},
				services: map[string][]string{"jobs1": {"worker"}, "app1": {"web"}, "app2": {"web"}},
				needs:    map[string][]string{"worker": {"web"}},
			},
			want: [][]string{{"app1"}, {"jobs1"}, {"app2"}},
		},
		{
			// Every server runs both services: each finds what it needs
			// on itself.
			name: "needed_service_on_the_same_server",
			work: work{
				servers:  []string{"web1", "web2"},
				services: map[string][]string{"web1": {"web", "worker"}, "web2": {"web", "worker"}},
				needs:    map[string][]string{"worker": {"web"}},
			},
			want: [][]string{{"web1"}, {"web2"}},
		},
		{
			// REL-027-5.
			name: "servers_that_need_each_other",
			work: work{
				servers:  []string{"app1", "app2", "app3"},
				services: map[string][]string{"app1": {"web", "mailer"}, "app2": {"worker", "api"}, "app3": {"cron"}},
				needs:    map[string][]string{"worker": {"web"}, "mailer": {"api"}},
			},
			want: [][]string{{"app1", "app2"}, {"app3"}},
		},
		{
			name: "group_after_the_server_that_it_needs",
			work: work{
				servers:  []string{"a", "b", "c"},
				services: map[string][]string{"a": {"x"}, "b": {"y", "p"}, "c": {"z", "q"}},
				needs:    map[string][]string{"x": {"y"}, "p": {"z"}, "q": {"y"}},
			},
			want: [][]string{{"b", "c"}, {"a"}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.work.units(); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("units: got %q, want %q", got, tt.want)
			}
		})
	}
}

// A service starts only after one new container of every service that
// it needs and that the rollout replaces is ready on some server. A
// container of the release that runs on a server already counts: a run
// that continues a release finds it so.
//
// Spec: SVC-032, REL-027, REL-037
func TestWork_Stuck(t *testing.T) {
	// worker needs web. The first batch replaces worker only, and the
	// second batch replaces web.
	later := work{
		servers:  []string{"web1", "web2", "web3"},
		services: map[string][]string{"web1": {"worker"}, "web2": {"worker"}, "web3": {"web", "worker"}},
		needs:    map[string][]string{"worker": {"web"}},
	}
	rolled := [][]string{{"web1", "web2"}, {"web3"}}
	tests := []struct {
		name string
		// ready holds the services of which a container of the release
		// runs already.
		ready    map[string]bool
		services []string
		servers  []string
	}{
		{name: "no_container_of_the_release", services: []string{"worker"}, servers: []string{"web1", "web2"}},
		{name: "container_of_the_release_runs_already", ready: map[string]bool{"web": true}},
		{name: "container_of_another_service_runs", ready: map[string]bool{"worker": true}, services: []string{"worker"}, servers: []string{"web1", "web2"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := later
			w.ready = tt.ready
			services, servers := w.stuck(rolled, false)
			if !slices.Equal(services, tt.services) || !slices.Equal(servers, tt.servers) {
				t.Errorf("stuck: got the services %q on %q, want %q on %q", services, servers, tt.services, tt.servers)
			}
		})
	}
}

// A run that continues a release whose needed service is at the release
// on the servers of the first batch, and is replaced on a server of a
// later batch, has a plan: the services of the first batch do not wait
// for a container that runs already.
//
// Spec: REL-037, SVC-032, REL-027
func TestPlan_ContinuationWithANeededServiceThatRuns(t *testing.T) {
	r := newVersion(later(t, history(t, shop), shop+"deploy: {batch_size: 2}\n", nil, nil))
	draft, err := Prepare(r)
	if err != nil {
		t.Fatalf("Prepare: got error %v, want a draft", err)
	}
	// An interrupted run made web current on web1 and web2 and reached
	// nothing else.
	compared := seen(draft)
	compared["web1"]["web"] = Compared{Action: comparedUnchanged}
	compared["web2"]["web"] = Compared{Action: comparedUnchanged}
	plan, err := draft.Plan(compared)
	if err != nil {
		t.Fatalf("Plan: got error %v, want a plan", err)
	}
	if want := [][]string{{"web1", "web2"}, {"web3"}}; !reflect.DeepEqual(plan.Batches.List, want) {
		t.Errorf("batches: got %q, want %q", plan.Batches.List, want)
	}
	for _, server := range plan.Servers {
		want := map[string]Action{"web": ActionUnchanged, "worker": ActionReplace}
		if server.Name == "web3" {
			want["web"] = ActionReplace
		}
		for _, step := range server.Steps {
			if step.Action != want[step.Service] {
				t.Errorf("%s on %s: got the action %s, want %s", step.Service, server.Name, step.Action, want[step.Service])
			}
		}
	}
}

// A placement, dependencies and a batch size that no order satisfies are
// a configuration error, which names the services, the servers and the
// batch size.
//
// Spec: REL-027, SVC-032
func TestPrepare_NoOrderOfTheServers(t *testing.T) {
	const servers = `version: 1
project: shop
servers:
  s1: {host: 203.0.113.31}
  s2: {host: 203.0.113.32}
`
	// REL-027-4, REL-027-5 and SVC-032-2.
	crossed := servers + `services:
  web: {servers: [s1], command: [bin/web]}
  worker: {servers: [s2], command: [bin/worker], needs: [web]}
  api: {servers: [s2], command: [bin/api]}
  mailer: {servers: [s1], command: [bin/mailer], needs: [api]}
`
	// REL-027-7 and SVC-032-4.
	waiting := servers + `services:
  a: {servers: [s1], command: [bin/a], needs: [b]}
  c: {servers: [s2], command: [bin/c], needs: [d]}
  b: {servers: [s2], command: [bin/b]}
  d: {servers: [s1], command: [bin/d]}
`
	tests := []struct {
		name string
		text string
		// names holds what the error names, or is nil for a valid
		// configuration, and batches the batches of a valid one.
		names   []string
		batches [][]string
	}{
		{name: "group_larger_than_a_batch", text: crossed + "deploy: {batch_size: 1}\n", names: []string{"web", "worker", "api", "mailer", "s1", "s2", "batch size of 1"}},
		{name: "group_in_one_batch", text: crossed + "deploy: {batch_size: 2}\n", batches: [][]string{{"s1", "s2"}}},
		{name: "services_wait_for_each_other", text: waiting, names: []string{"a", "b", "c", "d", "s1", "s2", "batch size of 2"}},
		{name: "services_wait_for_each_other_in_batches_of_one", text: waiting + "deploy: {batch_size: 1}\n", names: []string{"a", "b", "c", "d", "s1", "s2", "batch size of 1"}},
		{name: "parallel_services_do_not_wait_for_each_other", text: waiting + "deploy: {parallel_services: true}\n", batches: [][]string{{"s1", "s2"}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := load(t, tt.text).request(t, nil, nil)
			draft, err := Prepare(r)
			if tt.names == nil {
				if err != nil {
					t.Fatalf("Prepare: got error %v, want a draft", err)
				}
				plan, err := draft.Plan(seen(draft))
				if err != nil || !reflect.DeepEqual(plan.Batches.List, tt.batches) {
					t.Errorf("batches: got %q and error %v, want %q", plan.Batches.List, err, tt.batches)
				}
				return
			}
			var invalid *exit.StructuredError
			if !errors.As(err, &invalid) {
				t.Fatalf("Prepare: got error %v, want an *exit.StructuredError", err)
			}
			if invalid.Class != exit.InvalidConfiguration || invalid.Code != exit.ConfigInvalid || invalid.Scope.Phase != "validate" {
				t.Errorf("error: got the class %d, the code %s and the phase %q, want invalid configuration, config.invalid and validate", invalid.Class, invalid.Code, invalid.Scope.Phase)
			}
			for _, name := range tt.names {
				if !strings.Contains(invalid.Message, name) {
					t.Errorf("message: got %q, want it to name %q", invalid.Message, name)
				}
			}
			// The offline plan computes the same order and fails in the
			// same way.
			r.Mode, r.Observed = ModeOffline, nil
			if _, err := Offline(r); !errors.As(err, &invalid) || invalid.Code != exit.ConfigInvalid {
				t.Errorf("Offline: got error %v, want the same configuration error", err)
			}
		})
	}
}

// Unchanged servers belong to no batch, and a percentage is taken of the
// servers in the rollout.
//
// Spec: REL-010, REL-027
func TestPlan_BatchesOfTheRollout(t *testing.T) {
	first := history(t, fourServers)
	r := newVersion(later(t, first, fourServers, nil, nil))
	_, plan := planned(t, r)
	// The second version reaches web1 and web3. The same run again rolls
	// out the two other servers.
	observed := deployed(r, plan)
	observed["web2"], observed["web4"] = first.Observed["web2"], first.Observed["web4"]
	again := newVersion(later(t, Request{Observed: observed}, fourServers, nil, nil))
	draft, plan := planned(t, again)
	if !draft.Decision.Continued {
		t.Fatalf("decision: got %+v, want the continuation of the release", draft.Decision)
	}
	if want := [][]string{{"web2"}, {"web4"}}; !reflect.DeepEqual(plan.Batches.List, want) || plan.Batches.Size != 1 {
		t.Errorf("batches: got %q of the size %d, want %q of the size 1, which is 50%% of the two servers in the rollout", plan.Batches.List, plan.Batches.Size, want)
	}
	for _, server := range plan.Servers {
		unchanged := server.Name == "web1" || server.Name == "web3"
		if (server.Status == StatusUnchanged) != unchanged || (server.Batch == 0) != unchanged {
			t.Errorf("%s: got the status %s and the batch %d, want an unchanged server exactly in no batch", server.Name, server.Status, server.Batch)
		}
	}
	if !slices.Equal(plan.Rollout, []string{"web1", "web2", "web3", "web4"}) {
		t.Errorf("order of the servers: got %q, want the order of the inventory", plan.Rollout)
	}
}

// Two services that both run on every server are rolled out one server at
// a time, although one needs the other. Case REL-027-9.
//
// Spec: REL-010, REL-027
func TestPlan_NeededServiceOnEveryServerInBatchesOfOne(t *testing.T) {
	r := load(t, `version: 1
project: shop
servers:
  app1: {host: 203.0.113.11}
  app2: {host: 203.0.113.12}
  app3: {host: 203.0.113.13}
deploy: {batch_size: 1}
services:
  web: {servers: [app1, app2, app3], command: [bin/web]}
  worker: {servers: [app1, app2, app3], command: [bin/worker], needs: [web]}
`).request(t, nil, nil)
	_, plan := planned(t, r)
	if want := [][]string{{"app1"}, {"app2"}, {"app3"}}; !reflect.DeepEqual(plan.Batches.List, want) {
		t.Errorf("batches: got %q, want %q", plan.Batches.List, want)
	}
}

// A percentage of the servers that have a change can be smaller than a
// group of the rollout: the batches then hold as many servers as the
// group, and this is no error. Case REL-027-10.
//
// Spec: REL-010, REL-027
func TestPlan_GroupLargerThanThePercentageOfTheChange(t *testing.T) {
	var servers strings.Builder
	var others []string
	for number := 1; number <= 10; number++ {
		name := "app" + strconv.Itoa(number)
		servers.WriteString("  " + name + ": {host: 203.0.113." + strconv.Itoa(10+number) + "}\n")
		if number > 2 {
			others = append(others, name)
		}
	}
	text := "version: 1\nproject: shop\nservers:\n" + servers.String() + `deploy: {batch_size: 20%}
services:
  web: {servers: [app1], command: [bin/web]}
  worker: {servers: [app2], command: [bin/worker], needs: [web]}
  api: {servers: [app2], command: [bin/api]}
  mailer: {servers: [app1], command: [bin/mailer], needs: [api]}
  cron: {servers: [` + strings.Join(others, ", ") + `], command: [bin/cron]}
`
	first := history(t, text)
	r := newVersion(later(t, first, text, nil, nil))
	_, plan := planned(t, r)
	// The second version reached every server but the first three.
	observed := deployed(r, plan)
	for _, name := range []string{"app1", "app2", "app3"} {
		observed[name] = first.Observed[name]
	}
	_, plan = planned(t, newVersion(later(t, Request{Observed: observed}, text, nil, nil)))
	if want := [][]string{{"app1", "app2"}, {"app3"}}; !reflect.DeepEqual(plan.Batches.List, want) || plan.Batches.Size != 2 {
		t.Errorf("batches: got %q of the size %d, want %q of the size 2, which is that of the group and not 20%% of the three servers", plan.Batches.List, plan.Batches.Size, want)
	}
}
