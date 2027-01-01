package planner

import (
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/state"
)

// history deploys the first release of the tests to every server of a
// configuration and returns the request with what the servers hold
// afterwards.
func history(t *testing.T, text string) Request {
	t.Helper()
	r := load(t, text).request(t, nil, nil)
	_, plan := planned(t, r)
	r.Observed = deployed(r, plan)
	return r
}

// later returns the request of a later run of another configuration, or
// of the same one, against what the servers of an earlier request hold.
func later(t *testing.T, earlier Request, text string, servers, services []string) Request {
	t.Helper()
	f := load(t, text)
	r := f.request(t, servers, services)
	r.Now = secondTime()
	for name := range r.Observed {
		if obs, held := earlier.Observed[name]; held {
			r.Observed[name] = obs
		}
	}
	return r
}

// newVersion makes a request deploy the second version of the tests.
func newVersion(r Request) Request {
	f := fixture{effective: r.Effective, inventory: r.Inventory}
	r.Release = f.release(versionTwo, manifestTwo, digestTwo)
	return r
}

// The configurations of the scenarios beside shop.
const (
	// shopChanged is shop with another environment of worker.
	shopChanged = shop + `    environment:
      QUEUES: default,slow
`
	// shopReports is shop with a third service, which shopChanged and
	// shop no longer declare.
	shopReports = shop + `  reports:
    servers: [web1]
    command: [bin/reports]
`
	// shopHook is shop with an entry at the hook point pre-switch.
	shopHook = shop + `hooks:
  pre-switch:
    - {run: bin/migrate}
`
	// shopOneByOne is shop with batches of one server and a pause.
	shopOneByOne = shop + `deploy:
  batch_size: 1
  batch_pause: 30s
`
	// shopParallel is shop with a third service and parallel services.
	shopParallel = shop + `  mailer:
    servers: [web1, web2, web3]
    command: [bin/mailer]
    restart: on-failure
deploy:
  parallel_services: true
`
	// shopDatabase is shop with a stateful service that worker needs.
	shopDatabase = `version: 1
project: shop
servers:
  web1: {host: 203.0.113.11, user: deploy}
services:
  web:
    command: [bin/web]
  worker:
    command: [bin/worker]
    needs: [db]
  db:
    stateful: true
    image: "postgres:17"
`
	// shopSealed is shop with a service that receives a secret as a file
	// and has a read-only root filesystem, which is not planned yet.
	shopSealed = `version: 1
project: shop
servers:
  web1: {host: 203.0.113.11, user: deploy}
secrets:
  db_password: {environment: SHOP_DB_PASSWORD}
services:
  web:
    command: [bin/web]
  worker:
    command: [bin/worker]
    read_only: true
    secrets: [db_password]
`
	// fourServers has four servers and batches of half of them.
	fourServers = `version: 1
project: shop
servers:
  web1: {host: 203.0.113.11}
  web2: {host: 203.0.113.12}
  web3: {host: 203.0.113.13}
  web4: {host: 203.0.113.14}
services:
  web:
    servers: [web1, web2, web3, web4]
    command: [bin/web]
deploy:
  batch_size: 50%
`
	// acrossServers places a worker on the first server of the inventory
	// that needs the service web of the second one.
	acrossServers = `version: 1
project: shop
servers:
  jobs1: {host: 203.0.113.21}
  app1: {host: 203.0.113.22}
services:
  worker:
    servers: [jobs1]
    command: [bin/worker]
    needs: [web]
  web:
    servers: [app1]
    command: [bin/web]
  api:
    servers: [app1]
    command: [bin/api]
deploy:
  batch_size: 1
`
)

// scenarios returns the plans of the recorded observations, by the name
// of their golden files.
func scenarios() map[string]func(t *testing.T) *Plan {
	return map[string]func(t *testing.T) *Plan{
		"first_deployment_on_three_servers": func(t *testing.T) *Plan {
			t.Helper()
			_, plan := planned(t, load(t, shop).request(t, nil, nil))
			return plan
		},
		"same_version_again": func(t *testing.T) *Plan {
			t.Helper()
			_, plan := planned(t, later(t, history(t, shop), shop, nil, nil))
			return plan
		},
		"new_version": func(t *testing.T) *Plan {
			t.Helper()
			_, plan := planned(t, newVersion(later(t, history(t, shop), shop, nil, nil)))
			return plan
		},
		"configuration_change_of_one_service": func(t *testing.T) *Plan {
			t.Helper()
			r := later(t, history(t, shop), shopChanged, nil, nil)
			r.Release.ManifestHash = manifestTwo
			_, plan := planned(t, r)
			return plan
		},
		"continuation_of_a_release": func(t *testing.T) *Plan {
			t.Helper()
			return continuation(t)
		},
		"mixed_state": func(t *testing.T) *Plan {
			t.Helper()
			// web1 runs the first release and holds the record and a
			// leftover of an interrupted run, web2 runs the second
			// release, and web3 holds nothing.
			first := history(t, shop)
			second := newVersion(later(t, first, shop, nil, nil))
			_, plan := planned(t, second)
			run, _ := plan.Run("web1")
			interrupted := recordOf(run, 2, state.StatusPending, nil)
			observed := deployed(second, plan)
			observed["web1"] = after(first.Observed["web1"], interrupted)
			observed["web3"] = Observation{Records: Records{Missing: true}}
			third := later(t, Request{Observed: observed}, shop, nil, nil)
			third.Release = fixture{effective: third.Effective, inventory: third.Inventory}.release("c81f02d", manifestTri, digestOne)
			third.Now = secondTime().AddDate(0, 0, 1)
			draft, err := Prepare(third)
			if err != nil {
				t.Fatalf("Prepare: got error %v, want a draft", err)
			}
			compared := seen(draft)
			compared["web1"]["worker"] = Compared{Action: comparedReplace, Leftovers: 1}
			plan, err = draft.Plan(compared)
			if err != nil {
				t.Fatalf("Plan: got error %v, want a plan", err)
			}
			return plan
		},
		"limit_to_one_server": func(t *testing.T) *Plan {
			t.Helper()
			_, plan := planned(t, newVersion(later(t, history(t, shop), shopHook, []string{"web2"}, nil)))
			return plan
		},
		"limit_to_one_service": func(t *testing.T) *Plan {
			t.Helper()
			_, plan := planned(t, newVersion(later(t, history(t, shop), shop, nil, []string{"worker"})))
			return plan
		},
		"batches_of_one": func(t *testing.T) *Plan {
			t.Helper()
			_, plan := planned(t, newVersion(later(t, history(t, shop), shopOneByOne, nil, nil)))
			return plan
		},
		"batches_of_half": func(t *testing.T) *Plan {
			t.Helper()
			_, plan := planned(t, newVersion(later(t, history(t, fourServers), fourServers, nil, nil)))
			return plan
		},
		"dependency_between_services": func(t *testing.T) *Plan {
			t.Helper()
			_, plan := planned(t, newVersion(later(t, history(t, acrossServers), acrossServers, nil, nil)))
			return plan
		},
		"service_no_longer_declared": func(t *testing.T) *Plan {
			t.Helper()
			r := later(t, history(t, shopReports), shop, nil, nil)
			r.Release.ManifestHash = manifestTwo
			_, plan := planned(t, r)
			return plan
		},
		"unobserved_server": func(t *testing.T) *Plan {
			t.Helper()
			r := newVersion(later(t, history(t, shop), shop, nil, nil))
			r.Mode = ModeDryRun
			r.Observed["web3"] = Observation{Unobserved: true, Cause: "the connection to 203.0.113.13 timed out"}
			_, plan := planned(t, r)
			return plan
		},
		"offline": func(t *testing.T) *Plan {
			t.Helper()
			r := load(t, shop).request(t, []string{"web1"}, nil)
			r.Mode, r.Observed = ModeOffline, nil
			// The image of worker is not known without a registry.
			delete(r.Release.Images, "worker")
			plan, err := Offline(r)
			if err != nil {
				t.Fatalf("Offline: got error %v, want a plan", err)
			}
			return plan
		},
		"recreate": func(t *testing.T) *Plan {
			t.Helper()
			r := later(t, history(t, shop), shop, nil, nil)
			r.Options.Recreate = true
			_, plan := planned(t, r)
			return plan
		},
		"parallel_services": func(t *testing.T) *Plan {
			t.Helper()
			_, plan := planned(t, newVersion(later(t, history(t, shopParallel), shopParallel, nil, nil)))
			return plan
		},
		"held_back": func(t *testing.T) *Plan {
			t.Helper()
			r := newVersion(later(t, history(t, shopDatabase), shopDatabase, nil, nil))
			obs := r.Observed["web1"]
			obs.Left = []string{"db"}
			r.Observed["web1"] = obs
			_, plan := planned(t, r)
			return plan
		},
		"stateful_services_created": func(t *testing.T) *Plan {
			t.Helper()
			// A first deployment to a server that holds an external volume
			// and nothing else: every stateful service is created.
			created := func(service string, volumes ...Volume) Compared {
				return Compared{Action: statefulCreate, Stateful: &Found{State: foundNotDeployed, Volumes: volumes, Image: imageOfStateful(service)}}
			}
			r := withStateful(load(t, shopStorage).request(t, nil, nil), digestDatabase)
			_, plan := plannedWith(t, r, map[string]Compared{
				"db": created("db", newVolumes()...), "search": created("search"), "queue": created("queue"), "cache": created("cache"),
			})
			return plan
		},
		"stateful_services_found": func(t *testing.T) *Plan {
			t.Helper()
			// A later deployment finds each stateful service in another
			// state: the container of db is gone, the update of search was
			// interrupted, the container of queue has exited, and the stop
			// of cache was interrupted. The image of each has a newer
			// digest by now.
			first := withStateful(load(t, shopStorage).request(t, nil, nil), digestDatabase)
			_, plan := plannedWith(t, first, map[string]Compared{"db": running(), "search": running(), "queue": running(), "cache": running()})
			r := withStateful(newVersion(later(t, Request{Observed: deployed(first, plan)}, shopStorage, nil, nil)), digestLater)
			_, plan = plannedWith(t, r, map[string]Compared{
				"db": {Action: statefulFromRecord, Leftovers: 1, Stateful: &Found{
					State: foundNoContainer, Differs: []string{"definition", "image"}, Image: imageOfStateful("db"),
					Volumes: []Volume{{Name: "legacy_reports", External: true, Exists: true}, {Name: "shop-default-pgdata", Exists: true}},
				}},
				"search": {Action: statefulNone, Stateful: &Found{State: foundUpdate, Left: true, Differs: []string{"image"}, Image: imageOfStateful("search")}},
				"queue":  {Action: statefulNone, Stateful: &Found{State: foundDown, Differs: []string{"image"}, Image: imageOfStateful("queue")}},
				"cache":  {Action: statefulStop, Stateful: &Found{State: foundStopped, Differs: []string{"image"}, Image: imageOfStateful("cache")}},
			})
			return plan
		},
		"service_with_a_secret": func(t *testing.T) *Plan {
			t.Helper()
			_, plan := planned(t, load(t, shopSealed).request(t, nil, nil))
			return plan
		},
		"stopped_on_purpose": func(t *testing.T) *Plan {
			t.Helper()
			// worker is stopped on purpose on web1, where its kept
			// container still runs after an interrupted stop, and on web2,
			// where the stop is complete.
			r := later(t, history(t, shop), shop, []string{"web1", "web2"}, nil)
			draft, err := Prepare(r)
			if err != nil {
				t.Fatalf("Prepare: got error %v, want a draft", err)
			}
			compared := seen(draft)
			compared["web1"]["worker"] = Compared{Action: comparedStop}
			plan, err := draft.Plan(compared)
			if err != nil {
				t.Fatalf("Plan: got error %v, want a plan", err)
			}
			return plan
		},
	}
}

// continuation returns the plan of a run that continues the second
// release: it succeeded on web1, failed on web2 after web was made
// current, and was not started on web3.
func continuation(t *testing.T) *Plan {
	t.Helper()
	first := history(t, shop)
	second := newVersion(later(t, first, shop, nil, nil))
	_, plan := planned(t, second)
	observed := map[string]Observation{"web3": first.Observed["web3"]}
	run, _ := plan.Run("web1")
	observed["web1"] = after(first.Observed["web1"], recordOf(run, 2, state.StatusSucceeded, nil))
	run, _ = plan.Run("web2")
	observed["web2"] = after(first.Observed["web2"], recordOf(run, 2, state.StatusFailed, map[string]string{"worker": state.ResultFailed}))
	again := newVersion(later(t, Request{Observed: observed}, shop, nil, nil))
	again.Now = secondTime().AddDate(0, 0, 1)
	_, plan = planned(t, again)
	return plan
}

// The text and the JSON form of the plans of recorded observations,
// against the stored expected plans.
//
// Spec: REL-003, REL-010, REL-013, REL-015, REL-016, REL-017, REL-018, REL-019, REL-020, REL-021, REL-022, REL-023, REL-024, REL-025, REL-026, REL-027, REL-037, REL-042, REL-043
// Spec: SVC-023, SVC-029, SVC-031, SVC-032, SVC-043, CLI-014, CLI-023, DAT-007, DAT-008
func TestPlan_Golden(t *testing.T) {
	for name, build := range scenarios() {
		t.Run(name, func(t *testing.T) {
			plan := build(t)
			text := plan.Text()
			golden(t, "plan/"+name+".txt", []byte(text))
			golden(t, "plan/"+name+".json", indented(t, plan.Document()))
			for _, dash := range []string{"\u2013", "\u2014"} {
				if strings.Contains(text, dash) {
					t.Errorf("text of the plan: got a dash %q, want none", dash)
				}
			}
		})
	}
}
