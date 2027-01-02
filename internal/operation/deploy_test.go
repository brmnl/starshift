package operation

import (
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/deploy"
	"github.com/brmnl/starshift/internal/engine/model"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/output"
)

// The boundaries of one server in the phases of a deployment, as a run
// without an interruption shows them.
const (
	// identifySteps asks the engine of a server for what it reports
	// about itself, as the first request to it, and checks the server:
	// its facts and the file VERSION of its state directory. auditSteps
	// appends the start entry to the audit log, and endSteps the end
	// entry. checkSteps compares the networks of the project in the
	// preflight phase.
	identifySteps = "Info server-facts state-read"
	auditSteps    = "audit-append"
	endSteps      = "audit-append"
	checkSteps    = "NetworkList"
	// startSteps are the steps of a server before its release records
	// are read, in a run with the option --yes.
	startSteps = identifySteps + " " + auditSteps + " " + checkSteps
	// routeSteps reads the default routes of a server, when its plan is
	// known.
	routeSteps = "server-routes"
	// imageSteps looks up the one image of both services, before the
	// pending record of a server on which a container is created.
	imageSteps = "ImageInspect"
	// networkSteps creates the default network of the project, after the
	// pending record of a first deployment.
	networkSteps = "NetworkList NetworkCreate"
	// compareSteps observes one service.
	compareSteps = "ContainerList state-read"
	// createSteps creates the first container of a service.
	createSteps = "ContainerList state-read state-write ContainerCreate ContainerStart ContainerInspect ContainerInspect ContainerInspect state-write"
	// overlapSteps replaces the container of web with overlap.
	overlapSteps = "ContainerList state-read ContainerCreate ContainerStart ContainerInspect ContainerInspect ContainerInspect state-write " +
		"ContainerInspect ContainerUpdate ContainerKill ContainerWait ContainerRemove"
	// stopFirstSteps replaces the container of worker stop-first.
	stopFirstSteps = "ContainerList state-read state-write ContainerInspect ContainerUpdate ContainerKill ContainerWait ContainerRemove " +
		"ContainerCreate ContainerStart ContainerInspect ContainerInspect ContainerInspect state-write"
)

// A first deployment takes the lock on every server, writes the audit
// entries, creates every service in the batches of the plan, and closes
// the record of every server as succeeded. The same deployment again
// changes nothing.
//
// Spec: REL-012, REL-024, REL-019, REL-027, REL-034, REL-036, STA-007, STA-008, STA-011, STA-025, CLI-029
func TestDeploy_FirstDeployment(t *testing.T) {
	t.Parallel()
	w := newWorld(t, shop)
	first := w.attempt(t.Context(), 1, w.one(), plain(), nil)
	result := first.result
	if result.Class != exit.Success || result.Outcome != output.OutcomeSucceeded || result.StateAfter != output.AfterChanged {
		t.Errorf("result: got the class %d, the outcome %s and the state %s with %s, want 0, succeeded and changed", result.Class, result.Outcome, result.StateAfter, codes(result))
	}
	if got, want := outcomes(result), "web1:succeeded web2:succeeded web3:succeeded"; got != want {
		t.Errorf("outcomes: got %q, want %q", got, want)
	}
	if result.Release != releaseOne || result.Version != versionOne || result.Mixed || len(result.Next) != 0 {
		t.Errorf("result: got the release %q, the version %q, mixed %t and %d next actions, want %q, %q and a uniform environment", result.Release, result.Version, result.Mixed, len(result.Next), releaseOne, versionOne)
	}
	// Case REL-012-1, for the phases of an existing version.
	if got, want := first.events.phases(), "lock:done preflight:done prepare:done rollout:done finalise:done"; got != want {
		t.Errorf("phases: got %q, want %q", got, want)
	}
	// The servers are read, and the directories of the project and
	// environment are created with the pending record, before the first
	// container. web is created before worker, which needs it.
	steps := startSteps + " state-list state-list " + compareSteps + " " + compareSteps + " " + routeSteps + " " + imageSteps +
		" state-mkdir state-mkdir state-mkdir state-write " + networkSteps + " " + createSteps + " " + createSteps +
		" state-write state-list state-read state-list " + endSteps
	for index, name := range w.names {
		server := result.Servers[index]
		// Batches of two: web1 and web2, then web3.
		if want := index/2 + 1; server.Batch != want {
			t.Errorf("batch of %s: got %d, want %d", name, server.Batch, want)
		}
		if server.Before != "" || server.BeforeUnknown || server.Current != releaseOne || server.CurrentUnknown {
			t.Errorf("releases of %s: got %+v, want none before and %s afterwards", name, server, releaseOne)
		}
		if got, want := servicesOf(result, name), "web:done worker:done"; got != want {
			t.Errorf("services of %s: got %q, want %q", name, got, want)
		}
		if got := first.boundaries(name); got != steps {
			t.Errorf("boundaries of %s:\n got %q\nwant %q", name, got, steps)
		}
		// Case REL-024-1.
		if got, want := w.records(name), "1:one:succeeded"; got != want {
			t.Errorf("records of %s: got %q, want %q", name, got, want)
		}
		// Case STA-025-1.
		if got, want := w.entries(name, 1), "start end:one:succeeded:0"; got != want {
			t.Errorf("audit entries of %s: got %q, want %q", name, got, want)
		}
		// Case STA-007-1: the containers carry the operation identifier.
		listed, err := w.servers[name].ContainerList(t.Context(), nil)
		if err != nil {
			t.Fatalf("ContainerList: got %v, want no error", err)
		}
		for _, c := range listed {
			if c.Labels[deploy.LabelOperation] != operationOf(1) {
				t.Errorf("operation of the container %s on %s: got %q, want %q", c.Name, name, c.Labels[deploy.LabelOperation], operationOf(1))
			}
		}
	}
	w.settled(releaseOne)

	// Case REL-019-1 and CLI-029-18: the same deployment again.
	started := map[string]string{}
	for _, name := range w.names {
		listed, err := w.servers[name].ContainerList(t.Context(), nil)
		if err != nil {
			t.Fatalf("ContainerList: got %v, want no error", err)
		}
		for _, c := range listed {
			inspected, err := w.servers[name].ContainerInspect(t.Context(), c.ID)
			if err != nil {
				t.Fatalf("ContainerInspect: got %v, want no error", err)
			}
			started[name] += c.ID + " " + inspected.StartedAt.String() + ";"
		}
	}
	again := w.attempt(t.Context(), 2, w.one(), plain(), nil)
	result = again.result
	if result.Class != exit.Success || result.Outcome != output.OutcomeUnchanged || result.StateAfter != output.AfterUnchanged {
		t.Errorf("second result: got the class %d, the outcome %s and the state %s, want 0, unchanged and unchanged", result.Class, result.Outcome, result.StateAfter)
	}
	if got, want := outcomes(result), "web1:unchanged web2:unchanged web3:unchanged"; got != want {
		t.Errorf("second outcomes: got %q, want %q", got, want)
	}
	if got, want := again.events.phases(), "lock:done preflight:done prepare:skipped rollout:skipped finalise:done"; got != want {
		t.Errorf("second phases: got %q, want %q", got, want)
	}
	unchanged := startSteps + " state-list state-read state-list " + compareSteps + " " + compareSteps + " " + routeSteps + " " + endSteps
	for index, name := range w.names {
		if got := again.boundaries(name); got != unchanged {
			t.Errorf("second boundaries of %s:\n got %q\nwant %q", name, got, unchanged)
		}
		if got, want := w.records(name), "1:one:succeeded"; got != want {
			t.Errorf("records of %s after the second deployment: got %q, want %q and no further record", name, got, want)
		}
		if got, want := w.entries(name, 2), "start end:one:unchanged:0"; got != want {
			t.Errorf("second audit entries of %s: got %q, want %q", name, got, want)
		}
		if server := result.Servers[index]; server.Batch != 0 || server.Before != releaseOne || server.Current != releaseOne || len(server.Services) != 0 {
			t.Errorf("second result of %s: got %+v, want no batch and the release %s before and afterwards", name, server, releaseOne)
		}
		now := ""
		listed, err := w.servers[name].ContainerList(t.Context(), nil)
		if err != nil {
			t.Fatalf("ContainerList: got %v, want no error", err)
		}
		for _, c := range listed {
			inspected, err := w.servers[name].ContainerInspect(t.Context(), c.ID)
			if err != nil {
				t.Fatalf("ContainerInspect: got %v, want no error", err)
			}
			now += c.ID + " " + inspected.StartedAt.String() + ";"
		}
		if now != started[name] {
			t.Errorf("containers of %s after the second deployment: got %q, want the same identifiers and start times %q", name, now, started[name])
		}
	}
	w.settled(releaseOne)
}

// A deployment over a previous release replaces web with overlap and
// worker stop-first on every server, each server by a run of its own,
// and leaves every server on the new release.
//
// Spec: REL-015, REL-016, REL-017, REL-021, REL-027, REL-035, STA-025, CLI-020
func TestDeploy_OverAPreviousRelease(t *testing.T) {
	t.Parallel()
	w := newWorld(t, shop)
	w.deployed()
	run := w.attempt(t.Context(), 1, w.two(), plain(), nil)
	result := run.result
	if result.Class != exit.Success || result.StateAfter != output.AfterChanged || result.Release != releaseTwo {
		t.Fatalf("result: got the class %d, the state %s and the release %q with %s, want 0, changed and %q", result.Class, result.StateAfter, result.Release, codes(result), releaseTwo)
	}
	steps := startSteps + " state-list state-read state-list " + compareSteps + " " + compareSteps + " " + routeSteps + " " + imageSteps +
		" state-write " + overlapSteps + " " + stopFirstSteps +
		" state-write state-list state-read state-read state-list " + endSteps
	for index, name := range w.names {
		if got := run.boundaries(name); got != steps {
			t.Errorf("boundaries of %s:\n got %q\nwant %q", name, got, steps)
		}
		if server := result.Servers[index]; server.Outcome != output.ServerSucceeded || server.Before != releaseOne || server.Current != releaseTwo {
			t.Errorf("result of %s: got %+v, want a server that succeeded from %s to %s", name, server, releaseOne, releaseTwo)
		}
		if got, want := w.records(name), "1:one:succeeded 2:two:succeeded"; got != want {
			t.Errorf("records of %s: got %q, want %q", name, got, want)
		}
		if got, want := w.entries(name, 1), "start end:two:succeeded:0"; got != want {
			t.Errorf("audit entries of %s: got %q, want %q", name, got, want)
		}
	}
	w.settled(releaseTwo)

	// The servers of the first batch are started before the server of
	// the second one, which starts after both have finished.
	var order []string
	for _, e := range run.events.events {
		switch event := e.(type) {
		case output.ServerStarted:
			order = append(order, "start:"+event.Server)
			if want := map[string]int{web1: 1, web2: 1, web3: 2}[event.Server]; event.Batch != want || event.Batches != 2 {
				t.Errorf("start of %s: got batch %d of %d, want batch %d of 2", event.Server, event.Batch, event.Batches, want)
			}
		case output.ServerFinished:
			order = append(order, "end:"+event.Server)
		}
	}
	if got, want := strings.Join(order, " "), "start:web1 start:web2 end:web1 end:web2 start:web3 end:web3"; got != want {
		t.Errorf("order of the servers: got %q, want %q", got, want)
	}
}

// broken makes an image on a server one whose container ends before it
// is ready, and repaired makes it start again.
func (w *world) broken(server, image string) {
	w.servers[server].AddImage(model.Image{Process: failing()}, image)
}

func (w *world) repaired(server, image string) {
	w.servers[server].AddImage(model.Image{Process: healthy()}, image)
}

// A server whose new container does not become ready fails: the other
// server of its batch runs to its end, no later batch starts, and the
// record of the server of the later batch is closed as not started. The
// report states the mixed state with the two commands that settle it,
// and running the deployment again completes the release.
//
// Spec: REL-028, REL-030, REL-034, REL-035, REL-037, OPR-029, STA-011, STA-025, CLI-020, CLI-023, CLI-029
func TestDeploy_ServerFailsInTheFirstBatch(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		// broken are the servers on which the new container fails.
		broken []string
		// first makes the deployment the first one, on servers that hold
		// nothing.
		first bool
		// outcomes, class, state and errors are those of the result.
		outcomes string
		class    exit.Class
		outcome  output.Outcome
		state    output.StateAfter
		errors   string
		// records and audit are what each server holds afterwards.
		records map[string]string
		audit   map[string]string
		// next are the commands of a mixed state.
		next []string
		// again are the outcomes of the same deployment after the repair,
		// or empty when it is not run again.
		again string
	}{
		{
			// Cases REL-028-1, REL-035-1, CLI-020-1 and CLI-029-1.
			name: "one_server", broken: []string{web2},
			outcomes: "web1:succeeded web2:failed web3:not_started", class: exit.Partial, outcome: output.OutcomePartial, state: output.AfterPartial,
			errors: "rollout.not_ready/1@web2",
			records: map[string]string{
				web1: "1:one:succeeded 2:two:succeeded",
				web2: "1:one:succeeded 2:two:failed/error",
				web3: "1:one:succeeded 2:two:failed/not_started",
			},
			audit: map[string]string{
				web1: "start end:two:succeeded:5",
				web2: "start end:two:failed:5:rollout.not_ready",
				web3: "start end:two:not_started:5:rollout.not_ready",
			},
			next: []string{
				"starshift deploy --version " + versionTwo + " --servers web2,web3",
				"starshift rollback " + releaseOne + " --servers web1",
			},
			again: "web1:unchanged web2:succeeded web3:succeeded",
		},
		{
			// Cases OPR-029, CLI-029-2 and REL-024, in a first deployment:
			// one error for each server, and no release is current
			// anywhere.
			name: "both_servers_of_the_batch_in_a_first_deployment", broken: []string{web1, web2}, first: true,
			outcomes: "web1:failed web2:failed web3:not_started", class: exit.Failed, outcome: output.OutcomeFailed, state: output.AfterUnchanged,
			errors: "rollout.not_ready/1@web1 rollout.not_ready/1@web2",
			records: map[string]string{
				web1: "1:one:failed/error",
				web2: "1:one:failed/error",
				web3: "1:one:failed/not_started",
			},
			audit: map[string]string{
				web1: "start end:one:failed:1:rollout.not_ready",
				web2: "start end:one:failed:1:rollout.not_ready",
				web3: "start end:one:not_started:1:rollout.not_ready",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t, shop)
			release, image, before := w.one(), imageOne, ""
			if !tt.first {
				w.deployed()
				release, image, before = w.two(), imageTwo, "web:one:running worker:one:running"
			}
			for _, name := range tt.broken {
				w.broken(name, image)
			}
			run := w.attempt(t.Context(), 1, release, plain(), nil)
			result := run.result
			if got := outcomes(result); got != tt.outcomes {
				t.Errorf("outcomes: got %q, want %q", got, tt.outcomes)
			}
			if result.Class != tt.class || result.Outcome != tt.outcome || result.StateAfter != tt.state {
				t.Errorf("result: got the class %d, the outcome %s and the state %s, want %d, %s and %s", result.Class, result.Outcome, result.StateAfter, tt.class, tt.outcome, tt.state)
			}
			if got := codes(result); got != tt.errors {
				t.Errorf("errors: got %q, want %q", got, tt.errors)
			}
			for _, name := range w.names {
				if got := w.records(name); got != tt.records[name] {
					t.Errorf("records of %s: got %q, want %q", name, got, tt.records[name])
				}
				if got := w.entries(name, 1); got != tt.audit[name] {
					t.Errorf("audit entries of %s: got %q, want %q", name, got, tt.audit[name])
				}
			}
			// Case REL-030-1: the failed server serves what it served, its
			// new container is removed, and the error shows where its log
			// tail is kept.
			for _, name := range tt.broken {
				if got := w.serving(name); got != before {
					t.Errorf("containers of %s: got %q, want %q", name, got, before)
				}
				if got, want := servicesOf(result, name), "web:failed worker:not_started"; got != want {
					t.Errorf("services of %s: got %q, want %q", name, got, want)
				}
			}
			for _, reported := range result.Errors {
				if reported.Scope.Service != web || reported.Scope.Phase != string(output.PhaseRollout) || !strings.Contains(reported.Observed, "its log tail kept") {
					t.Errorf("error: got %+v, want the service web, the phase rollout and the kept log tail", reported)
				}
			}
			var next []string
			for _, action := range result.Next {
				next = append(next, action.Command)
			}
			if got, want := strings.Join(next, "\n"), strings.Join(tt.next, "\n"); got != want || result.Mixed != (len(tt.next) > 0) {
				t.Errorf("mixed state: got %t with the commands\n%s\nwant %t with\n%s", result.Mixed, got, len(tt.next) > 0, want)
			}
			// The server of the later batch was not touched.
			if got := w.serving(web3); got != before {
				t.Errorf("containers of %s: got %q, want %q", web3, got, before)
			}
			if got, want := servicesOf(result, web3), "web:not_started worker:not_started"; got != want {
				t.Errorf("services of %s: got %q, want %q", web3, got, want)
			}

			if tt.again == "" {
				return
			}
			// Case REL-037-1: the cause is repaired, and the same
			// deployment runs again.
			for _, name := range tt.broken {
				w.repaired(name, image)
			}
			again := w.attempt(t.Context(), 2, w.two(), plain(), nil)
			if got := outcomes(again.result); got != tt.again || again.result.Class != exit.Success || again.result.Release != releaseTwo {
				t.Errorf("second deployment: got %q with the class %d and the release %q, want %q, 0 and the release %q continued", got, again.result.Class, again.result.Release, tt.again, releaseTwo)
			}
			w.settled(releaseTwo)
		})
	}
}
