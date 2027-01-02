package operation

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/deploy"
	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/exit"
)

// externalShop returns the configuration shop with an external network of
// one of its services.
func externalShop(service, network string) string {
	return strings.Replace(shop, "    command: [bin/"+service+"]\n", "    command: [bin/"+service+"]\n    network: {external: ["+network+"]}\n", 1)
}

// network creates a network on the named servers, as a person does by hand.
func (w *world) network(name string, labels map[string]string, servers ...string) {
	w.tb.Helper()
	for _, server := range servers {
		if _, err := w.servers[server].NetworkCreate(w.tb.Context(), engine.NetworkSpec{Name: name, Labels: labels}); err != nil {
			w.tb.Fatalf("NetworkCreate on %s: got %v, want no error", server, err)
		}
	}
}

// driven is an engine on which a network has another driver.
type driven struct {
	engine.Engine
	network, driver string
}

func (d driven) NetworkList(ctx context.Context, labels map[string]string) ([]engine.Network, error) {
	listed, err := d.Engine.NetworkList(ctx, labels)
	for i := range listed {
		if listed[i].Name == d.network {
			listed[i].Driver = d.driver
		}
	}
	return listed, err
}

// An external network that a new container cannot be attached to refuses the
// deployment in the preflight phase, on every server that lacks it and before
// anything changes on any server: the containers of the former release run on,
// also that of a service that is replaced stop-first, and no record is
// written. Case NET-024-2.
//
// Spec: NET-024, NET-041
func TestDeploy_ExternalNetworkThatDoesNotFit(t *testing.T) {
	t.Parallel()
	foreign := map[string]string{deploy.LabelProject: "blog", deploy.LabelEnvironment: "default"}
	tests := []struct {
		name, service, network string
		labels                 map[string]string
		// on are the servers that hold the network, and driver is its driver
		// where it is not bridge.
		on     []string
		driver string
		want   string
	}{
		{name: "missing_on_one_server", service: web, network: "monitoring", on: []string{web1, web2}, want: "net.external_network_missing/4@web3"},
		{name: "missing_for_a_stop_first_service", service: worker, network: "monitoring", want: "net.external_network_missing/4@web1 net.external_network_missing/4@web2 net.external_network_missing/4@web3"},
		{name: "ingress_network_of_another_project", service: web, network: "blog-default-ingress", labels: foreign, on: []string{web1, web2, web3}, want: "net.external_network_reserved/4@web1 net.external_network_reserved/4@web2 net.external_network_reserved/4@web3"},
		{name: "another_driver", service: web, network: "flat", on: []string{web1, web2, web3}, driver: "macvlan", want: "net.external_network_unsupported/4@web1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t, shop)
			w.deployed()
			w.network(tt.network, tt.labels, tt.on...)
			containers, records := map[string]string{}, map[string]string{}
			for _, name := range w.names {
				containers[name], records[name] = w.identities(name), w.records(name)
			}
			w.effective, w.inventory = w.configured(externalShop(tt.service, tt.network))
			run := w.attempt(t.Context(), 2, w.two(), plain(), func(_ *Request, reach fleet) {
				if tt.driver != "" {
					link := reach.links[web1]
					link.Engine = driven{Engine: link.Engine, network: tt.network, driver: tt.driver}
					reach.links[web1] = link
				}
			})
			if run.result.Class != exit.Refused || codes(run.result) != tt.want {
				t.Fatalf("result: got the class %d with %s, want 4 with %s", run.result.Class, codes(run.result), tt.want)
			}
			if got := run.result.Errors[0]; got.Scope.Service != tt.service || !strings.Contains(got.Message+got.Cause+got.Observed, tt.network) {
				t.Errorf("error: got %+v, want one that names %s and %s", got, tt.service, tt.network)
			}
			for _, name := range w.names {
				if got := w.identities(name); got != containers[name] {
					t.Errorf("containers of %s: got %q, want %q", name, got, containers[name])
				}
				if got := w.records(name); got != records[name] {
					t.Errorf("records of %s: got %q, want %q", name, got, records[name])
				}
			}
		})
	}
}

// A container joins its external network with the alias
// <project>-<environment>-<service> and the priority 0, and stays on it with
// the next release. Each server is asked for its networks no more often than
// without one. Case NET-024-1, as far as the model server shows it.
//
// Spec: NET-024, NET-004
func TestDeploy_ExternalNetwork(t *testing.T) {
	t.Parallel()
	reference := newWorld(t, shop)
	plainRun := reference.attempt(t.Context(), 1, reference.one(), plain(), nil)
	w := newWorld(t, externalShop(web, "monitoring"))
	w.network("monitoring", nil, w.names...)
	first := w.attempt(t.Context(), 1, w.one(), plain(), nil)
	if first.result.Class != exit.Success {
		t.Fatalf("first deployment: got the class %d with %s, want 0", first.result.Class, codes(first.result))
	}
	if got, want := first.boundaries(web1), plainRun.boundaries(web1); got != want {
		t.Errorf("boundaries of web1:\n got %q\nwant %q", got, want)
	}
	if result, _ := w.deployOnce(2, w.two()); result.Class != exit.Success {
		t.Fatalf("second deployment: got the class %d with %s, want 0", result.Class, codes(result))
	}
	for _, name := range w.names {
		listed, err := w.servers[name].ContainerList(t.Context(), map[string]string{deploy.LabelService: web})
		if err != nil || len(listed) != 1 {
			t.Fatalf("containers of web on %s: got %d and %v, want one", name, len(listed), err)
		}
		inspected, err := w.servers[name].ContainerInspect(t.Context(), listed[0].ID)
		if err != nil {
			t.Fatalf("ContainerInspect: got %v, want no error", err)
		}
		at := slices.IndexFunc(inspected.Networks, func(a engine.Attachment) bool { return a.Network == "monitoring" })
		if len(inspected.Networks) != 2 || at < 0 {
			t.Fatalf("networks of web on %s: got %+v, want the default network and monitoring", name, inspected.Networks)
		}
		if got := inspected.Networks[at]; !slices.Contains(got.Aliases, "shop-default-web") || slices.Contains(got.Aliases, web) || got.GatewayPriority != 0 {
			t.Errorf("attachment to monitoring on %s: got %+v, want the alias shop-default-web alone and the priority 0", name, got)
		}
	}
}

// A rollback creates its containers from the recorded definitions, so a
// network that a record names and that is gone refuses it in the same way.
//
// Spec: NET-024, REL-039
func TestRollback_ExternalNetworkThatIsGone(t *testing.T) {
	t.Parallel()
	w := newWorld(t, externalShop(worker, "monitoring"))
	w.network("monitoring", nil, w.names...)
	w.deployed()
	w.effective, w.inventory = w.configured(shop)
	if result, _ := w.deployOnce(2, w.two()); result.Class != exit.Success {
		t.Fatalf("second deployment: got the class %d with %s, want 0", result.Class, codes(result))
	}
	listed, err := w.servers[web2].NetworkList(t.Context(), nil)
	if err != nil {
		t.Fatalf("NetworkList: got %v, want no error", err)
	}
	for _, network := range listed {
		if network.Name == "monitoring" {
			if err := w.servers[web2].NetworkRemove(t.Context(), network.ID); err != nil {
				t.Fatalf("NetworkRemove: got %v, want no error", err)
			}
		}
	}
	before := map[string]string{}
	for _, name := range w.names {
		before[name] = w.identities(name) + w.records(name)
	}
	result, _ := w.rollbackOnce(3, "", nil)
	if result.Class != exit.Refused || codes(result) != "net.external_network_missing/4@web2" {
		t.Fatalf("rollback: got the class %d with %s, want 4 and the missing network of web2", result.Class, codes(result))
	}
	for _, name := range w.names {
		if got := w.identities(name) + w.records(name); got != before[name] {
			t.Errorf("containers and records of %s: got %q, want %q", name, got, before[name])
		}
	}
}

// A stateful service is checked as well: by the configuration for its first
// creation, and by its record when it is created again, whatever the
// configuration says then.
//
// Spec: NET-024, DAT-007
func TestDeploy_StatefulServiceWithAnExternalNetwork(t *testing.T) {
	t.Parallel()
	w := statefulWorld(t, shopStateful+"    network: {external: [monitoring]}\n")
	refused := func(run int, release string) {
		t.Helper()
		got := w.attempt(t.Context(), run, versioned(release), plain(), withDatabase(taggedOne))
		if got.result.Class != exit.Refused || codes(got.result) != "net.external_network_missing/4@web1" {
			t.Fatalf("deployment %d: got the class %d with %s, want 4 and the missing network", run, got.result.Class, codes(got.result))
		}
	}
	refused(1, versionOne)
	w.untouchedByChecks(t)

	w.network("monitoring", nil, web1)
	w.storedDatabase()
	if err := w.servers[web1].ContainerRemove(t.Context(), w.databaseContainer().ID, engine.RemoveOptions{Force: true}); err != nil {
		t.Fatalf("ContainerRemove: got %v, want no error", err)
	}
	listed, err := w.servers[web1].NetworkList(t.Context(), nil)
	if err != nil {
		t.Fatalf("NetworkList: got %v, want no error", err)
	}
	for _, network := range listed {
		if network.Name == "monitoring" {
			if err := w.servers[web1].NetworkRemove(t.Context(), network.ID); err != nil {
				t.Fatalf("NetworkRemove: got %v, want no error", err)
			}
		}
	}
	w.effective, w.inventory = w.configured(shopStateful)
	refused(3, versionOne)
}

// The first creation of a stateful service locks and searches every server of
// the inventory. Its external network is needed on the server of the service
// alone: one that is missing there refuses the deployment before anything is
// created, and one that the other servers lack does not.
//
// Spec: NET-024, DAT-044
func TestDeploy_FirstCreationWithAnExternalNetwork(t *testing.T) {
	t.Parallel()
	w := statefulWorld(t, databaseOn(web1))
	external := databaseOn(web1) + "    network: {external: [monitoring]}\n"
	w.network("monitoring", nil, web2, web3)
	a := w.placedAs(1, external, nil)
	if a.result.Class != exit.Refused || codes(a.result) != "net.external_network_missing/4@web1" {
		t.Fatalf("deployment without the network on web1: got the class %d with %s, want 4 and the missing network", a.result.Class, codes(a.result))
	}
	if holding, volumes := w.instances(); len(holding) != 0 || len(volumes) != 0 {
		t.Errorf("instances of db: got %q with volumes on %q, want none", holding, volumes)
	}

	w = statefulWorld(t, databaseOn(web1))
	w.network("monitoring", nil, web1)
	if a := w.placedAs(1, external, nil); a.result.Class != exit.Success || databaseResult(a.result) != "create:done" {
		t.Fatalf("deployment with the network on web1 alone: got the class %d with %s and db %q, want 0 and db created", a.result.Class, codes(a.result), databaseResult(a.result))
	}
	w.stays()
}

// A task container takes over the external networks of its base service, so a
// missing one refuses the run before a container is created on any server. A
// run without an external network asks no server for its networks.
//
// Spec: NET-024, NET-004, TSK-002
func TestTask_ExternalNetwork(t *testing.T) {
	t.Parallel()
	w := taskWorld(t)
	if got := w.task(t.Context(), 2, []string{web1}, "bin/migrate", plain(), nil); got.result.Class != exit.Success || strings.Contains(got.boundaries(web1), "NetworkList") {
		t.Fatalf("run without an external network: got the class %d and the boundaries %q, want 0 and no list of networks", got.result.Class, got.boundaries(web1))
	}
	before := w.taskContainers()
	w.effective, w.inventory = w.configured(strings.Replace(shopTasks, "    command: [bin/web]\n", "    command: [bin/web]\n    network: {external: [monitoring]}\n", 1))
	w.network("monitoring", nil, web1)
	got := w.task(t.Context(), 3, []string{web1, web2}, "bin/migrate", plain(), func(r *TaskRequest) { r.Run = "0000000a0003" })
	if got.result.Class != exit.Refused || len(got.result.Errors) != 1 || got.result.Errors[0].Code != "net.external_network_missing" || got.result.Errors[0].Scope.Server != web2 {
		t.Fatalf("run: got the class %d with %v, want 4 and the missing network of web2", got.result.Class, got.result.Errors)
	}
	if after := w.taskContainers(); !slices.Equal(after, before) {
		t.Errorf("task containers: got %q, want %q", after, before)
	}
	w.network("monitoring", nil, web2)
	if got := w.task(t.Context(), 4, []string{web1, web2}, "bin/migrate", plain(), func(r *TaskRequest) { r.Run = "0000000a0004" }); got.result.Class != exit.Success {
		t.Errorf("run with the network: got the class %d with %v, want 0", got.result.Class, got.result.Errors)
	}
}

// No command that deletes objects touches an external network: neither the
// one that the project used, nor an empty one, nor one whose name begins as
// those of the project do. Case NET-024-4.
//
// Spec: NET-024, NET-007, OPR-031
func TestRemoveAndPrune_ExternalNetworks(t *testing.T) {
	t.Parallel()
	w := newWorld(t, externalShop(web, "shop-default-monitoring"))
	w.network("shop-default-monitoring", nil, w.names...)
	w.network("shop-default-empty", nil, w.names...)
	w.network("empty", nil, w.names...)
	w.upgraded()
	if result, _ := w.pruneOnce(2, nil); result.Class != exit.Success {
		t.Fatalf("prune: got the class %d with %s, want 0", result.Class, codes(result.Result))
	}
	const external = "empty shop-default-empty shop-default-monitoring"
	for _, name := range w.names {
		if got := strings.Join(slices.Sorted(slices.Values(w.networksOf(name))), " "); got != "empty shop-default-default shop-default-empty shop-default-monitoring" {
			t.Errorf("networks of %s after prune: got %q, want all of them", name, got)
		}
	}
	if result, events := w.removeOnce(3, nil); result.Class != exit.Success {
		t.Fatalf("remove: got the class %d with %v, want 0", result.Class, events.errorsOf())
	}
	for _, name := range w.names {
		if got := strings.Join(slices.Sorted(slices.Values(w.networksOf(name))), " "); got != external {
			t.Errorf("networks of %s after remove: got %q, want %q", name, got, external)
		}
	}
}
