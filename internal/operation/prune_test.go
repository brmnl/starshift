package operation

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/audit"
	"github.com/brmnl/starshift/internal/deploy"
	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/engine/fault"
	"github.com/brmnl/starshift/internal/engine/model"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/ingress"
	"github.com/brmnl/starshift/internal/output"
	"github.com/brmnl/starshift/internal/pruning"
	"github.com/brmnl/starshift/internal/state"
)

// pruneRequest returns the request of a clean-up of every server of the
// world, with the option --yes, for the run with a number.
func (w *world) pruneRequest(run int, reach Reach, events Reporter) PruneRequest {
	w.tb.Helper()
	return PruneRequest{
		Operation:   operationOf(run),
		Effective:   w.effective,
		Inventory:   w.inventory,
		Servers:     w.inventory.Servers,
		Yes:         true,
		Operator:    operator,
		ToolVersion: toolVersion,
		Reach:       reach,
		Events:      events,
		Clock:       w.clock,
	}
}

// pruneOnce runs one clean-up with the monitor of the invariants on every
// server. change changes the request before the run, or is nil.
func (w *world) pruneOnce(run int, change func(*PruneRequest, fleet)) (PruneResult, attempt) {
	w.tb.Helper()
	var result PruneResult
	a := w.injected(w.tb.Context(), plain(), fault.Options{}, func(ctx context.Context, reach fleet, events *recorder, held *locks) {
		request := w.pruneRequest(run, reach, events)
		request.take = held.take
		if change != nil {
			change(&request, reach)
		}
		result = Prune(ctx, request)
	})
	a.result = result.Result
	w.consistentPrune(result)
	w.locksFree(w.tb.Context())
	return result, a
}

// pruneUnwatched runs one clean-up without the monitor of the invariants,
// for a server that holds from the start a record that the monitor cannot
// read.
func (w *world) pruneUnwatched(run int) PruneResult {
	w.tb.Helper()
	result := Prune(w.tb.Context(), w.pruneRequest(run, w.direct(), &recorder{}))
	w.consistentPrune(result)
	w.locksFree(w.tb.Context())
	return result
}

// consistentPrune fails the test unless the result agrees with itself and
// every object of its list is either deleted or remaining.
func (w *world) consistentPrune(result PruneResult) {
	w.tb.Helper()
	w.consistent(result.Result)
	if result.StateAfter != output.AfterUnchanged {
		w.tb.Errorf("state after the command: got %s, want unchanged: it changes nothing that serves", result.StateAfter)
	}
	if result.List == nil || result.DryRun {
		return
	}
	for _, server := range result.List.Servers {
		if got, want := len(result.Done[server.Name])+len(result.Remaining[server.Name]), len(server.Candidates); got != want {
			w.tb.Errorf("objects of %s: got %d deleted or remaining, want the %d of the list", server.Name, got, want)
		}
	}
}

// pastRelease returns the identifier of an earlier release of the tests,
// and pastImage the image that only its record names.
func pastRelease(n int) string { return fmt.Sprintf("202611%02d-120000-0000000%d", n, n) }

func pastImage(n int) string {
	return fmt.Sprintf("registry.example.com/shop@sha256:%064d", n)
}

// seedPast brings every server to the release one, which is current, and
// gives it the records and the images of count earlier succeeded
// releases.
func (w *world) seedPast(count int) {
	w.tb.Helper()
	w.seed(0, w.one())
	for _, name := range w.names {
		files := seeding{tb: w.tb, files: w.servers[name].Files()}
		first := w.namespace.ReleasesDir() + "/"
		names, err := files.files.ReadDir(w.tb.Context(), w.namespace.ReleasesDir())
		if err != nil || len(names) != 1 {
			w.tb.Fatalf("release records of %s: got %q and %v, want one", name, names, err)
		}
		first += names[0]
		data, err := files.files.ReadFile(w.tb.Context(), first)
		if err != nil {
			w.tb.Fatalf("read %s: got %v, want no error", first, err)
		}
		if err := files.RemoveFile(w.tb.Context(), first); err != nil {
			w.tb.Fatalf("remove %s: got %v, want no error", first, err)
		}
		for n := 1; n <= count+1; n++ {
			record, err := state.DecodeRelease(first, data)
			if err != nil {
				w.tb.Fatalf("DecodeRelease: got %v, want no error", err)
			}
			record.Seq = uint64(n)
			if n <= count {
				record.Release = pastRelease(n)
				for service, held := range record.Services {
					held.Image = pastImage(n)
					record.Services[service] = held
				}
				w.servers[name].AddImage(model.Image{Process: healthy(), StartPeriod: true}, pastImage(n))
			}
			w.writeRecord(name, record)
		}
	}
}

// writeRecord writes a release record to a server.
func (w *world) writeRecord(name string, record state.Release) string {
	w.tb.Helper()
	file, err := w.namespace.ReleaseFile(record.Seq, record.Release)
	if err != nil {
		w.tb.Fatalf("ReleaseFile: got %v, want no error", err)
	}
	content, err := record.Encode()
	if err != nil {
		w.tb.Fatalf("Encode: got %v, want no error", err)
	}
	w.writeFile(name, file, content)
	return file
}

// writeFile writes a file of the state directory of a server.
func (w *world) writeFile(name, file string, content []byte) {
	w.tb.Helper()
	files := seeding{tb: w.tb, files: w.servers[name].Files()}
	if err := files.MakeDir(w.tb.Context(), file[:strings.LastIndexByte(file, '/')]); err != nil {
		w.tb.Fatalf("create the directory of %s: got %v, want no error", file, err)
	}
	if err := files.WriteFile(w.tb.Context(), file, content); err != nil {
		w.tb.Fatalf("write %s: got %v, want no error", file, err)
	}
}

// pastOf describes what a server holds of the earlier releases: the
// numbers of their records and of their images.
func (w *world) pastOf(name string) string {
	w.tb.Helper()
	records, images := "records:", " images:"
	names, err := w.servers[name].Files().ReadDir(w.tb.Context(), w.namespace.ReleasesDir())
	if err != nil {
		w.tb.Fatalf("list the release records of %s: got %v, want no error", name, err)
	}
	for n := 1; n < 10; n++ {
		if slices.ContainsFunc(names, func(file string) bool { return strings.Contains(file, pastRelease(n)) }) {
			records += fmt.Sprint(n)
		}
		if _, err := w.servers[name].ImageInspect(w.tb.Context(), pastImage(n)); err == nil {
			images += fmt.Sprint(n)
		}
	}
	return records + images
}

// The records beyond the retention are deleted with the images that only
// they name. The current release and the five releases kept for rollback
// keep both, and the services keep running. A second run finds nothing,
// says so and takes no lock.
//
// Cases OPR-036-1, OPR-036-2 and OPR-037-1.
//
// Spec: OPR-036, OPR-037, REL-008, IMG-043, IMG-044, STA-025, CLI-014
func TestPrune_BeyondTheRetention(t *testing.T) {
	t.Parallel()
	w := newWorld(t, shop)
	w.seedPast(8)
	serving := w.serving(web1)
	result, a := w.pruneOnce(1, nil)
	if got, want := outcomes(result.Result), "web1:succeeded web2:succeeded web3:succeeded"; got != want || result.Class != exit.Success {
		t.Fatalf("clean-up: got %q with the exit class %d and %s, want %q and 0", got, result.Class, codes(result.Result), want)
	}
	if got, want := a.events.phases(), "lock:done preflight:done rollout:done finalise:done"; got != want {
		t.Errorf("phases: got %q, want %q", got, want)
	}
	for _, name := range w.names {
		if got, want := w.pastOf(name), "records:45678 images:45678"; got != want {
			t.Errorf("earlier releases of %s: got %q, want %q", name, got, want)
		}
		if got := w.serving(name); got != serving || !strings.Contains(w.holds(name), "image:one") {
			t.Errorf("what %s holds: got %q and %q, want the current containers %q and their image", name, got, w.holds(name), serving)
		}
		if got, want := w.entries(name, 1), "start end:succeeded:0"; got != want {
			t.Errorf("audit entries of %s: got %q, want %q", name, got, want)
		}
	}
	log, err := audit.Read(t.Context(), w.servers[web1].Runner(), w.servers[web1].Files().Root())
	if err != nil || log.Entries[len(log.Entries)-1].Kind != string(audit.KindPrune) {
		t.Errorf("last audit entry: got %+v and the error %v, want the kind prune", log.Entries, err)
	}

	again, a := w.pruneOnce(2, nil)
	if again.Class != exit.Success || again.Outcome != output.OutcomeUnchanged || a.events.phases() != "" || w.entries(web1, 2) != "" {
		t.Errorf("second clean-up: got the exit class %d, the outcome %s, the phases %q and the audit entries %q, want 0, unchanged, no lock and no entry", again.Class, again.Outcome, a.events.phases(), w.entries(web1, 2))
	}
	if lines := strings.Join(again.Lines(), "\n"); !strings.Contains(lines, "Nothing can be deleted.") {
		t.Errorf("output of the second clean-up: got %q, want it to say that nothing can be deleted", lines)
	}
}

// The gate of a release goes with its last release record. A gate with an
// entry whose outcome is not known stays when the record goes, and the
// list names the command that settles it; the gate of a release that is
// kept is not listed.
//
// Case OPR-036-11.
//
// Spec: OPR-036, HKS-015
func TestPrune_Gates(t *testing.T) {
	t.Parallel()
	w := newWorld(t, shop)
	w.seedPast(8)
	w.putGateOf(web1, pastRelease(1), "migrate:completed:0")
	w.putGateOf(web1, pastRelease(2), "migrate:started:0")
	w.putGateOf(web1, pastRelease(5), "migrate:completed:0")
	result, _ := w.pruneOnce(1, nil)
	if result.Class != exit.Success {
		t.Fatalf("clean-up: got the exit class %d and %s, want 0", result.Class, codes(result.Result))
	}
	for n, want := range map[int]string{1: "", 2: "migrate:started", 5: "migrate:completed"} {
		if got := w.gate(web1, pastRelease(n)); got != want {
			t.Errorf("gate of the release %d: got %q, want %q", n, got, want)
		}
	}
	if got, want := w.pastOf(web1), "records:45678 images:45678"; got != want {
		t.Errorf("earlier releases: got %q, want %q", got, want)
	}
	lines := strings.Join(result.Lines(), "\n")
	if !strings.Contains(lines, w.gateFile(pastRelease(2))) || !strings.Contains(lines, "starshift recover --hooks completed") || strings.Contains(lines, pastRelease(5)) {
		t.Errorf("output: got\n%s\nwant the gate that stays with its next command, and nothing of a kept release", lines)
	}
}

// A dry run prints the list, asks nothing, takes no lock and changes
// nothing.
//
// Spec: OPR-036, CLI-014
func TestPrune_DryRun(t *testing.T) {
	t.Parallel()
	w := newWorld(t, shop)
	w.seedPast(6)
	w.heldOver(web2)
	before := w.pastOf(web2) + w.holds(web2)
	result, a := w.pruneOnce(1, func(request *PruneRequest, _ fleet) { request.DryRun, request.Yes = true, false })
	if result.Class != exit.Success || result.Outcome != output.OutcomeUnchanged || len(a.events.questions) != 0 || a.events.phases() != "" {
		t.Errorf("dry run: got the exit class %d, the outcome %s, %d questions and the phases %q, want 0, unchanged, none and no lock", result.Class, result.Outcome, len(a.events.questions), a.events.phases())
	}
	if after := w.pastOf(web2) + w.holds(web2); after != before || w.entries(web2, 1) != "" {
		t.Errorf("after the dry run: got %q and the audit entries %q, want %q and none", after, w.entries(web2, 1), before)
	}
	lines := strings.Join(result.Lines(), "\n")
	for _, want := range []string{
		"Clean-up of the project shop, environment default, on 3 servers: web1, web2, web3",
		"container shop-default-web-" + releaseTwo + "-left (web, leftover)",
		"image " + pastImage(1), "release record projects/shop/default/releases/", "Dry run: nothing was changed.",
	} {
		if !strings.Contains(lines, want) {
			t.Errorf("output of the dry run: got no %q in\n%s", want, lines)
		}
	}
}

// heldOver leaves on a server what an interrupted deployment and the
// command run leave: a leftover of web that runs, a task container that
// runs and one that has exited. It returns their identifiers.
func (w *world) heldOver(name string) (leftover, running, exited string) {
	w.tb.Helper()
	leftover = w.container(name, engine.ContainerSpec{
		Name: "shop-default-web-" + releaseTwo + "-left", Image: imageTwo,
		Labels: shopLabels(deploy.LabelService, web, deploy.LabelRelease, releaseTwo, deploy.LabelOperation, operationOf(0)),
	}, true)
	running = w.container(name, engine.ContainerSpec{
		Name:          "shop-default-web-task-0123456789ab",
		Labels:        shopLabels(deploy.LabelService, web, deploy.LabelTask, "report", deploy.LabelRun, "0123456789ab"),
		RestartPolicy: engine.RestartNo,
	}, true)
	exited = w.container(name, engine.ContainerSpec{
		Name:          "shop-default-worker-task-ba9876543210",
		Labels:        shopLabels(deploy.LabelService, worker, deploy.LabelTask, "-", deploy.LabelRun, "ba9876543210"),
		RestartPolicy: engine.RestartNo,
	}, true)
	server := w.servers[name]
	if err := server.ContainerKill(w.tb.Context(), exited, engine.SignalKill); err != nil {
		w.tb.Fatalf("ContainerKill: got %v, want no error", err)
	}
	if got := w.stateOf(name, exited); got != engine.StateExited {
		w.tb.Fatalf("task container: got the state %q, want it exited", got)
	}
	return leftover, running, exited
}

// The leftover of an interrupted run gets its stop signal, its log tail is
// kept and it is removed, and so is the task container that has exited.
// The current containers, the task container that runs, containers of
// services without a record, and everything that belongs to another
// project, to nobody, or to no kind that the command deletes, stays:
// volumes, networks, other containers and images.
//
// Cases OPR-036-4, OPR-037-4, OPR-039-1, SEC-023-1, SEC-023-8 and
// SEC-023-10.
//
// Spec: OPR-036, OPR-037, OPR-039, OPR-031, OPR-028, SEC-023, DAT-039
func TestPrune_LeftoversAndWhatStays(t *testing.T) {
	t.Parallel()
	w := newWorld(t, shop)
	w.seed(0, w.one())
	serving := w.serving(web2)
	leftover, running, exited := w.heldOver(web2)
	server := w.servers[web2]
	stays := []string{
		running,
		w.container(web2, engine.ContainerSpec{Name: "ghost", Labels: shopLabels(deploy.LabelService, "ghost")}, false),
		w.container(web2, engine.ContainerSpec{Name: "other-production-web", Labels: map[string]string{deploy.LabelProject: "other", deploy.LabelEnvironment: "production", deploy.LabelService: web}}, false),
		w.container(web2, engine.ContainerSpec{Name: "shop-default-web-debug"}, false),
	}
	unnamedImage := repositoryShop + "@sha256:" + strings.Repeat("7", 64)
	server.AddImage(model.Image{}, unnamedImage)
	for name, labels := range map[string]map[string]string{"shop-default-uploads": shopLabels(), "elsewhere": nil} {
		if _, err := server.VolumeCreate(t.Context(), engine.VolumeSpec{Name: name, Labels: labels}); err != nil {
			t.Fatalf("VolumeCreate: got %v, want no error", err)
		}
	}
	result, a := w.pruneOnce(1, nil)
	if got, want := outcomes(result.Result), "web1:unchanged web2:succeeded web3:unchanged"; got != want || result.Class != exit.Success {
		t.Fatalf("clean-up: got %q with the exit class %d and %s, want %q and 0", got, result.Class, codes(result.Result), want)
	}
	if got := w.stateOf(web2, leftover) + w.stateOf(web2, exited); got != "" {
		t.Errorf("leftover and exited task container: got the states %q, want both gone", got)
	}
	if got := a.boundaries(web2); !strings.Contains(got, "ContainerInspect ContainerKill ContainerWait ContainerLogs state-write ContainerRemove") {
		t.Errorf("requests to %s: got %q, want the stop signal, the log tail and the removal of the leftover", web2, got)
	}
	for _, id := range stays {
		if w.stateOf(web2, id) == "" {
			t.Errorf("container %s: got it gone, want it untouched", id)
		}
	}
	for _, c := range strings.Fields(serving) {
		if !strings.Contains(w.serving(web2), c) {
			t.Errorf("containers of %s: got %q, want the current one %q", web2, w.serving(web2), c)
		}
	}
	volumes, err := server.VolumeList(t.Context(), nil)
	if err != nil || len(volumes) != 2 {
		t.Errorf("volumes: got %+v and %v, want both", volumes, err)
	}
	if _, err := server.ImageInspect(t.Context(), unnamedImage); err != nil {
		t.Errorf("image that no release record names: got %v, want it held", err)
	}
	if !strings.Contains(w.holds(web2), "network:") {
		t.Errorf("what %s holds: got %q, want its network", web2, w.holds(web2))
	}
	kept := strings.Join(result.List.Server(web2).KeptLines(), "\n")
	for _, want := range []string{"container ghost (ghost, container of ghost): its service has no record", "0123456789ab (web, task container): it has not exited"} {
		if !strings.Contains(kept, want) {
			t.Errorf("kept: got no %q in\n%s", want, kept)
		}
	}
}

// A service that a run left without a current container keeps every
// container, and the list names the commands that continue. What else is
// listed is deleted.
//
// Case OPR-036-5.
//
// Spec: OPR-036, OPR-037, OPR-004
func TestPrune_ServiceThatIsBeingReplaced(t *testing.T) {
	t.Parallel()
	w := newWorld(t, shop)
	w.seedPast(6)
	// The deployment dies after the write of the mark of worker on web1.
	marked := fault.Interruption{}
	probe := newWorld(t, shop)
	probe.seedPast(6)
	full := probe.attempt(t.Context(), 1, probe.two(), plain(), nil)
	writes := 0
	for index, op := range full.calls[web1] {
		if op != "state-write" {
			continue
		}
		// The writes on web1: the pending record, the record of web, the
		// mark of worker.
		if writes++; writes == 3 {
			marked = at(fault.DeathAfter, web1, index+1)
		}
	}
	w.attempt(t.Context(), 1, w.two(), marked, nil)
	file, err := w.namespace.ServiceFile(worker)
	if err != nil {
		t.Fatalf("ServiceFile: got %v, want no error", err)
	}
	data, err := w.servers[web1].Files().ReadFile(t.Context(), file)
	if err != nil {
		t.Fatalf("read the record of worker: got %v, want no error", err)
	}
	if record, err := state.DecodeService(file, data); err != nil || !record.Replacing {
		t.Fatalf("record of worker: got %+v and %v, want the mark", record, err)
	}
	before := containersOf(t, w, web1, worker)
	result, _ := w.pruneOnce(2, nil)
	if result.Class != exit.Success {
		t.Fatalf("clean-up: got the exit class %d and %s, want 0", result.Class, codes(result.Result))
	}
	if got := containersOf(t, w, web1, worker); got != before || before == "" {
		t.Errorf("containers of worker: got %q, want %q untouched", got, before)
	}
	lines := strings.Join(result.Lines(), "\n")
	if want := "service worker (every container of the service): the service is being replaced; continue with starshift deploy, or starshift rollback, or starshift recover"; !strings.Contains(lines, want) {
		t.Errorf("output: got no %q in\n%s", want, lines)
	}
	if got := w.pastOf(web1); !strings.HasPrefix(got, "records:23456 ") {
		t.Errorf("earlier releases: got %q, want the first one deleted", got)
	}
}

// The container of a stateful service is never deleted, also when it was
// stopped on purpose, and neither is the image that only the record of
// the service names as the one before its last update.
//
// Case OPR-037-2.
//
// Spec: OPR-037, IMG-043, DAT-039
func TestPrune_StatefulService(t *testing.T) {
	t.Parallel()
	w := newWorld(t, shop)
	w.seedPast(7)
	db := w.statefulRecord(web1)
	if err := w.servers[web1].ContainerKill(t.Context(), db, engine.SignalKill); err != nil {
		t.Fatalf("ContainerKill: got %v, want no error", err)
	}
	file, err := w.namespace.StatefulFile("db")
	if err != nil {
		t.Fatalf("StatefulFile: got %v, want no error", err)
	}
	data, err := w.servers[web1].Files().ReadFile(t.Context(), file)
	if err != nil {
		t.Fatalf("read the record of db: got %v, want no error", err)
	}
	record, err := state.DecodeStateful(file, data)
	if err != nil {
		t.Fatalf("DecodeStateful: got %v, want no error", err)
	}
	earlier := record.Current
	earlier.Image = pastImage(1)
	record.Wanted, record.Previous = state.WantedStopped, &earlier
	if data, err = record.Encode(); err != nil {
		t.Fatalf("Encode: got %v, want no error", err)
	}
	w.writeFile(web1, file, data)
	result, _ := w.pruneOnce(1, nil)
	if result.Class != exit.Success {
		t.Fatalf("clean-up: got the exit class %d and %s, want 0", result.Class, codes(result.Result))
	}
	if got := w.stateOf(web1, db); got != engine.StateExited {
		t.Errorf("container of db: got the state %q, want it kept as it was", got)
	}
	if got, want := w.pastOf(web1), "records:34567 images:134567"; got != want {
		t.Errorf("earlier releases of %s: got %q, want %q", web1, got, want)
	}
}

// A stopped container that carries every label of a task and that the
// record of a service names as its current one stays, also when the record
// names it only after the list was confirmed.
//
// Spec: OPR-037, OPR-036, OPR-031
func TestPrune_CurrentContainerWithTheLabelsOfATask(t *testing.T) {
	t.Parallel()
	// name makes the record of an application or of a stateful service name
	// the container.
	name := map[string]func(t *testing.T, w *world, id string){
		"application": func(t *testing.T, w *world, id string) {
			t.Helper()
			file, err := w.namespace.ServiceFile(worker)
			if err != nil {
				t.Fatalf("ServiceFile: got %v, want no error", err)
			}
			data, err := w.servers[web1].Files().ReadFile(t.Context(), file)
			if err != nil {
				t.Fatalf("read the record of worker: got %v, want no error", err)
			}
			record, err := state.DecodeService(file, data)
			if err != nil {
				t.Fatalf("DecodeService: got %v, want no error", err)
			}
			record.Wanted, record.Container = state.WantedStopped, &state.Container{ID: id, Name: "named"}
			if data, err = record.Encode(); err != nil {
				t.Fatalf("Encode: got %v, want no error", err)
			}
			w.writeFile(web1, file, data)
		},
		"stateful": func(t *testing.T, w *world, id string) {
			t.Helper()
			file, err := w.namespace.StatefulFile("db")
			if err != nil {
				t.Fatalf("StatefulFile: got %v, want no error", err)
			}
			record := state.Stateful{
				Format: state.Format, Service: "db", Wanted: state.WantedStopped, Container: &state.Container{ID: id, Name: "named"},
				Current: state.Definition{Image: imageOne, DefinitionHash: "1:" + strings.Repeat("0", 64), Operation: operationOf(0), Operator: operator, Time: w.clock.Now()},
			}
			data, err := record.Encode()
			if err != nil {
				t.Fatalf("Encode: got %v, want no error", err)
			}
			w.writeFile(web1, file, data)
		},
	}
	for kind, named := range name {
		for _, late := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s_late_%t", kind, late), func(t *testing.T) {
				t.Parallel()
				w := newWorld(t, shop)
				w.seed(0, w.one())
				_, _, exited := w.heldOver(web1)
				w.heldOver(web2)
				events := &meanwhile{recorder: &recorder{}, during: func() {
					if late {
						named(t, w, exited)
					}
				}}
				if !late {
					named(t, w, exited)
				}
				result := Prune(t.Context(), w.pruneRequest(1, w.direct(), events))
				w.consistentPrune(result)
				if result.Class != exit.Success || len(result.Done[web2]) != 2 {
					t.Fatalf("clean-up: got the exit class %d, %s and %+v deleted on %s, want 0 and the two objects", result.Class, codes(result.Result), result.Done[web2], web2)
				}
				if got := w.stateOf(web1, exited); got != engine.StateExited {
					t.Errorf("current container with the labels of a task: got the state %q, want it kept as it was", got)
				}
				if !slices.ContainsFunc(result.List.Server(web1).Kept, func(k pruning.Kept) bool {
					return k.ID == exited && strings.Contains(k.Reason, "current container of the service")
				}) {
					t.Errorf("kept: got %+v, want the container with the reason", result.List.Server(web1).Kept)
				}
			})
		}
	}
}

// containersOf lists the containers of a service on a server with their
// states.
func containersOf(t *testing.T, w *world, server, service string) string {
	t.Helper()
	listed, err := w.servers[server].ContainerList(t.Context(), map[string]string{deploy.LabelService: service})
	if err != nil {
		t.Fatalf("ContainerList: got %v, want no error", err)
	}
	var parts []string
	for _, c := range listed {
		parts = append(parts, c.ID+":"+string(c.State))
	}
	return strings.Join(parts, " ")
}

// What a container or a record of another project or environment names is
// kept, and the record of the release is deleted all the same. Once
// nothing names the image any more, a later run does not list it. A server
// without the containerd image store keeps every image and the output says
// so.
//
// Cases OPR-036-6, OPR-036-7, OPR-037-3 and IMG-043-4.
//
// Spec: OPR-036, OPR-037, IMG-043, IMG-044
func TestPrune_ImagesThatStay(t *testing.T) {
	t.Parallel()
	w := newWorldOf(t, shop, shape{options: func(server string) model.Options {
		return model.Options{ClassicImageStore: server == web3}
	}})
	w.seedPast(9)
	user := w.container(web1, engine.ContainerSpec{Name: "other", Image: pastImage(1)}, true)
	// The environment staging of the same project names the image of the
	// second release on web1, and a file that cannot be read on web2.
	staging, err := state.NewNamespace("shop", "staging")
	if err != nil {
		t.Fatalf("NewNamespace: got %v, want no error", err)
	}
	own, err := w.namespace.ReleaseFile(2, pastRelease(2))
	if err != nil {
		t.Fatalf("ReleaseFile: got %v, want no error", err)
	}
	record, err := w.servers[web1].Files().ReadFile(t.Context(), own)
	if err != nil {
		t.Fatalf("read %s: got %v, want no error", own, err)
	}
	other, err := staging.ReleaseFile(2, pastRelease(2))
	if err != nil {
		t.Fatalf("ReleaseFile: got %v, want no error", err)
	}
	w.writeFile(web1, other, record)
	// A stateful service of staging names that of the third.
	data := state.Stateful{
		Format: state.Format, Service: "db", Wanted: state.WantedRunning,
		Current: state.Definition{Image: pastImage(3), DefinitionHash: "1:" + strings.Repeat("0", 64), Operation: operationOf(0), Operator: operator, Time: w.clock.Now()},
	}
	content, err := data.Encode()
	if err != nil {
		t.Fatalf("Encode: got %v, want no error", err)
	}
	file, err := staging.StatefulFile("db")
	if err != nil {
		t.Fatalf("StatefulFile: got %v, want no error", err)
	}
	w.writeFile(web1, file, content)
	w.writeFile(web2, other, []byte("{"))
	result := w.pruneUnwatched(1)
	if result.Class != exit.Success {
		t.Fatalf("clean-up: got the exit class %d and %s, want 0", result.Class, codes(result.Result))
	}
	for name, want := range map[string]string{
		web1: "records:56789 images:12356789", web2: "records:56789 images:123456789", web3: "records:56789 images:123456789",
	} {
		if got := w.pastOf(name); got != want {
			t.Errorf("earlier releases of %s: got %q, want %q", name, got, want)
		}
	}
	lines := strings.Join(result.Lines(), "\n")
	for _, want := range []string{"image in use by the container other", "a record of shop/staging names it", other + " cannot be read, and it can name the image", "the engine does not report the containerd image store"} {
		if !strings.Contains(lines, want) {
			t.Errorf("output: got no %q in\n%s", want, lines)
		}
	}
	if err := w.servers[web1].ContainerRemove(t.Context(), user, engine.RemoveOptions{Force: true}); err != nil {
		t.Fatalf("ContainerRemove: got %v, want no error", err)
	}
	if again := w.pruneUnwatched(2); !again.List.Empty() || len(again.List.Server(web1).Kept) != 0 {
		t.Errorf("second clean-up: got %+v, want no image listed that no record names", again.List)
	}
}

// A release record that cannot be read is listed as such and deleted after
// the confirmation only. Without a terminal and without --yes nothing is
// deleted and the command is refused, and so it is after another answer
// than yes.
//
// Cases OPR-036-3, OPR-036-8 and CLI-014-1.
//
// Spec: OPR-036, CLI-014
func TestPrune_Confirmation(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name        string
		interactive bool
		answer      string
		class       exit.Class
		outcome     output.Outcome
	}{
		{"no_terminal", false, "", exit.Refused, output.OutcomeOf(exit.Refused)},
		{"declined", true, "n\n", exit.Refused, output.OutcomeDeclined},
		{"confirmed", true, "YES\n", exit.Success, output.OutcomeSucceeded},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t, shop)
			w.seed(0, w.one())
			broken, err := w.namespace.ReleaseFile(2, pastRelease(2))
			if err != nil {
				t.Fatalf("ReleaseFile: got %v, want no error", err)
			}
			w.writeFile(web1, broken, []byte("{"))
			events := &recorder{interactive: tt.interactive}
			request := w.pruneRequest(1, w.direct(), events)
			request.Yes, request.Answers = false, strings.NewReader(tt.answer)
			result := Prune(t.Context(), request)
			w.consistentPrune(result)
			if result.Class != tt.class || result.Outcome != tt.outcome {
				t.Fatalf("clean-up: got the exit class %d, the outcome %s and %s, want %d and %s", result.Class, result.Outcome, codes(result.Result), tt.class, tt.outcome)
			}
			if len(events.questions) != 1 || !strings.Contains(strings.Join(events.questions[0].Impact, "\n"), "release record "+broken+" (release record that cannot be read)") {
				t.Errorf("question: got %+v, want one with the record that cannot be read", events.questions)
			}
			if gone := !strings.Contains(w.records(web1), "unreadable"); gone != (tt.class == exit.Success) {
				t.Errorf("records of %s: got %q, want the file deleted only after the confirmation", web1, w.records(web1))
			}
			if tt.class != exit.Success && events.phases() != "" {
				t.Errorf("phases: got %q, want no lock", events.phases())
			}
		})
	}
}

// What appeared between the confirmation and the lock is reported and
// stays, also with --yes, and what the confirmed list holds and became
// current since stays as well.
//
// Spec: OPR-036, OPR-037
func TestPrune_ObjectsThatAppearedSince(t *testing.T) {
	t.Parallel()
	for _, yes := range []bool{false, true} {
		t.Run(fmt.Sprintf("yes_%t", yes), func(t *testing.T) {
			t.Parallel()
			w := newWorld(t, shop)
			w.seed(0, w.one())
			confirmed, _, _ := w.heldOver(web2)
			var late string
			events := &meanwhile{recorder: &recorder{interactive: true}, during: func() {
				late = w.container(web2, engine.ContainerSpec{
					Name: "shop-default-web-" + releaseTwo + "-late", Labels: shopLabels(deploy.LabelService, web, deploy.LabelRelease, releaseTwo),
				}, true)
				// Another command made the leftover of web current.
				file, err := w.namespace.ServiceFile(web)
				if err != nil {
					t.Fatalf("ServiceFile: got %v, want no error", err)
				}
				data, err := w.servers[web2].Files().ReadFile(t.Context(), file)
				if err != nil {
					t.Fatalf("read the record of web: got %v, want no error", err)
				}
				record, err := state.DecodeService(file, data)
				if err != nil {
					t.Fatalf("DecodeService: got %v, want no error", err)
				}
				record.Container = &state.Container{ID: confirmed, Name: "left"}
				if data, err = record.Encode(); err != nil {
					t.Fatalf("Encode: got %v, want no error", err)
				}
				w.writeFile(web2, file, data)
			}}
			request := w.pruneRequest(1, w.direct(), events)
			request.Yes, request.Answers = yes, strings.NewReader("yes\n")
			result := Prune(t.Context(), request)
			w.consistentPrune(result)
			if result.Class != exit.Success || result.Outcome != output.OutcomeSucceeded {
				t.Fatalf("clean-up: got the exit class %d, the outcome %s and %s, want 0 and succeeded", result.Class, result.Outcome, codes(result.Result))
			}
			if w.stateOf(web2, late) != engine.StateRunning || w.stateOf(web2, confirmed) != engine.StateRunning {
				t.Errorf("containers: got the late one %q and the one that became current %q, want both running", w.stateOf(web2, late), w.stateOf(web2, confirmed))
			}
			// The former current container and the late one appeared.
			if _, warnings := texts(events.recorder); len(warnings) != 1 || !strings.Contains(warnings[0], "2 more objects can be deleted") {
				t.Errorf("warnings: got %q, want one that counts the objects that appeared", warnings)
			}
		})
	}
}

// A server that cannot be reached, a lock that another operation holds,
// and a record of a later format that is not older than the current
// release refuse the command on every server.
//
// Spec: OPR-036, STA-009, DST-027
func TestPrune_Refused(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		// unwatched states that the server holds a record that the monitor
		// of the invariants cannot read.
		unwatched bool
		prepare   func(t *testing.T, w *world) func()
		change    func(request *PruneRequest, reach fleet)
		code      string
	}{
		{name: "unreachable", change: func(_ *PruneRequest, reach fleet) { reach.down[web3] = context.DeadlineExceeded }, code: "server.unreachable/4@web3"},
		{name: "lock_held", code: "lock.held/4@web2", prepare: func(t *testing.T, w *world) func() {
			t.Helper()
			w.busy = map[string]bool{web2: true}
			hold := w.servers[web2].Files().Hold(t, w.namespace.Lock(), operationOf(9))
			return func() {
				if err := hold.Release(); err != nil {
					t.Errorf("release the lock of the other operation: got %v, want no error", err)
				}
			}
		}},
		{name: "later_format", unwatched: true, code: "state.unsupported_format/4@web2", prepare: func(t *testing.T, w *world) func() {
			t.Helper()
			file, err := w.namespace.ReleaseFile(8, pastRelease(8))
			if err != nil {
				t.Fatalf("ReleaseFile: got %v, want no error", err)
			}
			w.writeFile(web2, file, []byte(`{"format": 99}`))
			return func() {}
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t, shop)
			w.seedPast(6)
			before := w.pastOf(web1)
			if tt.prepare != nil {
				defer tt.prepare(t, w)()
			}
			var result PruneResult
			if tt.unwatched {
				result = w.pruneUnwatched(1)
			} else {
				result, _ = w.pruneOnce(1, tt.change)
			}
			if got := codes(result.Result); got != tt.code || result.Class != exit.Refused || outcomes(result.Result) != "web1:not_started web2:not_started web3:not_started" {
				t.Errorf("clean-up: got %q with the exit class %d and %q, want %q, 4 and no server started", got, result.Class, outcomes(result.Result), tt.code)
			}
			if got := w.pastOf(web1); got != before {
				t.Errorf("earlier releases of %s: got %q, want %q", web1, got, before)
			}
		})
	}
}

// stubborn is the engine of a server that refuses to remove one container
// and one image.
type stubborn struct {
	engine.Engine
	container, image string
}

var errStubborn = errors.New("the daemon answered 500: device or resource busy")

func (s *stubborn) ContainerRemove(ctx context.Context, id string, options engine.RemoveOptions) error {
	if id == s.container {
		return errStubborn
	}
	return s.Engine.ContainerRemove(ctx, id, options)
}

func (s *stubborn) ImageRemove(ctx context.Context, reference string) error {
	if reference == s.image {
		return errStubborn
	}
	return s.Engine.ImageRemove(ctx, reference)
}

// A deletion that fails gives the exit class 1, and the summary states
// what was deleted and what was not. The other objects and the other
// servers are processed, and what names an object that stays, stays with
// it: the record and the image of the release of a container, and the
// record of an image, so that the same command finds them again.
//
// Spec: OPR-036, CLI-028, SEC-023
func TestPrune_DeletionThatFails(t *testing.T) {
	t.Parallel()
	w := newWorld(t, shop)
	w.seedPast(8)
	leftover := w.container(web1, engine.ContainerSpec{
		Name: "shop-default-web-old", Image: pastImage(1), Labels: shopLabels(deploy.LabelService, web, deploy.LabelRelease, pastRelease(1)),
	}, false)
	_, _, exited := w.heldOver(web1)
	result, a := w.pruneOnce(1, func(_ *PruneRequest, reach fleet) {
		link := reach.links[web1]
		link.Engine = &stubborn{Engine: link.Engine, container: leftover, image: pastImage(2)}
		reach.links[web1] = link
	})
	if got, want := outcomes(result.Result), "web1:partial web2:succeeded web3:succeeded"; got != want || result.Class != exit.Failed {
		t.Fatalf("clean-up: got %q with the exit class %d and %s, want %q and 1", got, result.Class, codes(result.Result), want)
	}
	if got, want := codes(result.Result), "container.not_removed/1@web1 prune.deletion_failed/1@web1"; got != want {
		t.Errorf("errors: got %q, want %q", got, want)
	}
	if got, want := w.pastOf(web1), "records:1245678 images:1245678"; got != want {
		t.Errorf("earlier releases of %s: got %q, want %q", web1, got, want)
	}
	if got, want := w.pastOf(web2), "records:45678 images:45678"; got != want {
		t.Errorf("earlier releases of %s: got %q, want %q", web2, got, want)
	}
	if w.stateOf(web1, exited) != "" {
		t.Error("exited task container: got it held, want it removed although another deletion failed")
	}
	if got := len(result.Remaining[web1]); got != 5 {
		t.Errorf("remaining objects of %s: got %+v, want the container, two images and two records", web1, result.Remaining[web1])
	}
	if got := strings.Join(result.Lines(), "\n"); !strings.Contains(got, "  Deleted:") || !strings.Contains(got, "  Not deleted:\n    container shop-default-web-old") {
		t.Errorf("summary: got\n%s\nwant what was deleted and what was not", got)
	}
	if got := a.events.phases(); got != "lock:done preflight:done rollout:failed finalise:done" {
		t.Errorf("phases: got %q, want the rollout failed", got)
	}
	if again, _ := w.pruneOnce(2, nil); again.Class != exit.Success || w.pastOf(web1) != "records:45678 images:45678" {
		t.Errorf("second clean-up: got the exit class %d and %q, want 0 and the rest deleted", again.Class, w.pastOf(web1))
	}
}

// A traffic switch that died after the pointer file was replaced leaves
// the service record with the former container. The pointer file decides:
// the clean-up lets the switch module load it, drains the former container
// and removes it, and the new one stays. While the outcome of the last
// change of the ingress is unknown, nothing of the service is removed and
// the ingress is not replaced.
//
// Case ING-047-3.
//
// Spec: OPR-036, OPR-037, ING-047, ING-032
func TestPrune_ServiceWithARoute(t *testing.T) {
	t.Parallel()
	// The servers are rolled out one after the other, so that web1 is
	// complete in every run when the deployment dies on web2.
	deployed := func(t *testing.T) *routedWorld {
		t.Helper()
		w := newRoutedWorldOf(t, routedShop+"deploy:\n  batch_size: 1\n", edgeRepository)
		if first := w.attempt(t.Context(), 1, w.one(), plain(), shared); first.result.Class != exit.Success {
			t.Fatalf("first deployment: got the class %d with %s, want 0", first.result.Class, codes(first.result))
		}
		return w
	}
	// The write on web2 after which its pointer file names the new
	// container: every later one leaves it so.
	full := deployed(t)
	var writes []int
	for index, op := range full.attempt(t.Context(), 2, full.two(), plain(), shared).calls[web2] {
		if op == "state-write" {
			writes = append(writes, index+1)
		}
	}
	found := sort.Search(len(writes), func(n int) bool {
		w := deployed(t)
		former := w.pointerOf(web2)
		w.attempt(t.Context(), 2, w.two(), at(fault.DeathAfter, web2, writes[n]), shared)
		return w.pointerOf(web2) != former
	})
	if found == len(writes) {
		t.Fatal("interrupted deployment: got no write after which the pointer file names the new container")
	}
	switched := writes[found]
	// interrupted deploys the release one and then the release two, which
	// dies at that boundary: web1 holds the new container alone, and web2
	// both containers.
	interrupted := func(t *testing.T) *routedWorld {
		t.Helper()
		w := deployed(t)
		w.attempt(t.Context(), 2, w.two(), at(fault.DeathAfter, web2, switched), shared)
		for name, want := range map[string]int{web1: 1, web2: 2} {
			listed, err := w.servers[name].ContainerList(t.Context(), map[string]string{deploy.LabelService: web})
			if err != nil || len(listed) != want {
				t.Fatalf("starting state of %s: got %+v and %v, want %d containers of web", name, listed, err, want)
			}
		}
		return w
	}
	t.Run("switch_that_died", func(t *testing.T) {
		t.Parallel()
		w := interrupted(t)
		alias := w.pointerOf(web2)
		if w.caddies[web2].Current("shop-default", web) == alias {
			t.Fatal("starting state: got the module on the new container, want it on the former one")
		}
		edge := w.seen(web2).Container.ID
		result, _ := w.pruneOnce(3, nil)
		if result.Class != exit.Success || len(result.Done[web2]) != 1 || strings.HasSuffix(result.Done[web2][0].Name, alias) {
			t.Fatalf("clean-up: got the exit class %d, %s and %+v, want 0 and the former container removed", result.Class, codes(result.Result), result.Done[web2])
		}
		listed, err := w.servers[web2].ContainerList(t.Context(), map[string]string{deploy.LabelService: web})
		if err != nil || len(listed) != 1 || !strings.HasSuffix(listed[0].Name, alias) || listed[0].State != engine.StateRunning {
			t.Errorf("containers of web: got %+v and %v, want the new one running alone", listed, err)
		}
		if got := w.caddies[web2].Current("shop-default", web); got != alias {
			t.Errorf("switch module: got %q, want it on the current container %q", got, alias)
		}
		if seen := w.seen(web2); seen.State != ingress.Running || seen.Container.ID != edge {
			t.Errorf("ingress: got the state %q and the container %s, want it untouched", seen.State, seen.Container.ID)
		}
	})
	t.Run("clean_up_that_died", func(t *testing.T) {
		t.Parallel()
		probe := interrupted(t)
		_, full := probe.pruneOnce(3, nil)
		for index, op := range full.calls[web2] {
			if op != "ExecStart" && op != "ContainerKill" && op != "ContainerRemove" {
				continue
			}
			t.Run(fmt.Sprintf("%s_%d", op, index+1), func(t *testing.T) {
				t.Parallel()
				w := interrupted(t)
				alias := w.pointerOf(web2)
				w.injected(t.Context(), at(fault.DeathAfter, web2, index+1), fault.Options{}, func(ctx context.Context, reach fleet, events *recorder, held *locks) {
					request := w.pruneRequest(3, reach, events)
					request.take = held.take
					Prune(ctx, request)
				})
				if again, _ := w.pruneOnce(4, nil); again.Class != exit.Success {
					t.Fatalf("second clean-up: got the exit class %d and %s, want 0", again.Class, codes(again.Result))
				}
				listed, err := w.servers[web2].ContainerList(t.Context(), map[string]string{deploy.LabelService: web})
				if err != nil || len(listed) != 1 || !strings.HasSuffix(listed[0].Name, alias) || w.caddies[web2].Current("shop-default", web) != alias {
					t.Errorf("containers of web: got %+v and %v, want the current one alone, with the switch module on it", listed, err)
				}
			})
		}
	})
	t.Run("ingress_of_unknown_outcome", func(t *testing.T) {
		t.Parallel()
		w := interrupted(t)
		edge := w.seen(web2).Container.ID
		before := containersOf(t, w.world, web2, web)
		w.writeFile(web2, state.ActivationFile, []byte("{"))
		result, _ := w.pruneOnce(3, nil)
		if result.Class != exit.Success || containersOf(t, w.world, web2, web) != before || w.seen(web2).Container.ID != edge {
			t.Errorf("clean-up: got the exit class %d and %q, want 0, %q and the same ingress container", result.Class, containersOf(t, w.world, web2, web), before)
		}
		kept := result.List.Server(web2).Kept
		if !slices.ContainsFunc(kept, func(k pruning.Kept) bool { return k.Name == web && strings.Contains(k.Reason, "not known") }) {
			t.Errorf("kept: got %+v, want web with the reason", kept)
		}
	})
	t.Run("switch_module_that_does_not_answer", func(t *testing.T) {
		t.Parallel()
		w := interrupted(t)
		// web1 has one object to delete, and the failure on web2 does not
		// keep it.
		const task = "shop-default-worker-task-ba9876543210"
		exited := w.container(web1, engine.ContainerSpec{
			Name: task, RestartPolicy: engine.RestartNo,
			Labels: shopLabels(deploy.LabelService, worker, deploy.LabelTask, "-", deploy.LabelRun, "ba9876543210"),
		}, true)
		if err := w.servers[web1].ContainerKill(t.Context(), exited, engine.SignalKill); err != nil {
			t.Fatalf("ContainerKill: got %v, want no error", err)
		}
		before := containersOf(t, w.world, web2, web)
		result, _ := w.pruneOnce(3, func(_ *PruneRequest, reach fleet) {
			link := reach.links[web2]
			link.Engine = &mute{Engine: link.Engine}
			reach.links[web2] = link
		})
		if result.Class != exit.Failed || outcomes(result.Result) != "web1:succeeded web2:failed" || containersOf(t, w.world, web2, web) != before {
			t.Errorf("clean-up: got the exit class %d, %q, %s and %q, want 1, web2 failed and %q", result.Class, outcomes(result.Result), codes(result.Result), containersOf(t, w.world, web2, web), before)
		}
		if done := result.Done[web1]; len(done) != 1 || done[0].Name != task || w.stateOf(web1, exited) != "" {
			t.Errorf("deleted on web1: got %+v, want the exited task container alone", done)
		}
	})
}

// cameIntoUse is the engine of a server on which a task container was started
// again, and an image came into use, after the list was computed.
type cameIntoUse struct{ engine.Engine }

func (e *cameIntoUse) ContainerRemove(context.Context, string, engine.RemoveOptions) error {
	return &engine.ConflictError{Reason: engine.ConflictRunning}
}

func (e *cameIntoUse) ImageRemove(context.Context, string) error {
	return &engine.ConflictError{Reason: engine.ConflictInUse}
}

// What came into use since the list was computed stays, which is a
// warning and no failure. The record that names the image is deleted, and
// nothing deletes the image later.
//
// Case IMG-043-4.
//
// Spec: OPR-036, OPR-037, IMG-043, IMG-044
func TestPrune_ObjectsThatCameIntoUse(t *testing.T) {
	t.Parallel()
	w := newWorld(t, shop)
	w.seedPast(6)
	task := w.container(web1, engine.ContainerSpec{
		Name: "shop-default-web-task-0123456789ab", RestartPolicy: engine.RestartNo,
		Labels: shopLabels(deploy.LabelService, web, deploy.LabelTask, "report", deploy.LabelRun, "0123456789ab"),
	}, true)
	if err := w.servers[web1].ContainerKill(t.Context(), task, engine.SignalKill); err != nil {
		t.Fatalf("ContainerKill: got %v, want no error", err)
	}
	result, a := w.pruneOnce(1, func(_ *PruneRequest, reach fleet) {
		link := reach.links[web1]
		link.Engine = &cameIntoUse{Engine: link.Engine}
		reach.links[web1] = link
	})
	if result.Class != exit.Success || outcomes(result.Result) != "web1:succeeded web2:succeeded web3:succeeded" {
		t.Fatalf("clean-up: got the exit class %d with %q and %s, want 0 and every server succeeded", result.Class, outcomes(result.Result), codes(result.Result))
	}
	if !a.events.warned(warningPruneImage, web1) || !a.events.warned(warningPruneTask, web1) {
		_, warnings := texts(a.events)
		t.Errorf("warnings: got %q, want one for the image and one for the task container", warnings)
	}
	if got, want := w.pastOf(web1), "records:23456 images:123456"; got != want || w.stateOf(web1, task) == "" {
		t.Errorf("what %s holds: got %q, want %q and the task container", web1, got, want)
	}
}

// mute is the engine of a server on which no process can be started in a
// container.
type mute struct{ engine.Engine }

func (m *mute) ExecCreate(context.Context, string, engine.ExecSpec) (string, error) {
	return "", errStubborn
}

// The withdrawal of the route of a service dies at each of its changes on
// one server, and the clean-up follows. While the ingress holds the entry
// of the service, the container that its pointer file names stays and the
// switch module forwards to it, although the record of the service can
// name the new container already. Once the entry is gone, the container
// that the record names stays. A service that is being replaced keeps both.
// The next deployment completes the withdrawal, and leaves one container
// (case OPR-036-10).
//
// Spec: OPR-036, OPR-037, ING-023, ING-047
func TestPrune_RouteThatIsBeingWithdrawn(t *testing.T) {
	t.Parallel()
	const batches = "deploy:\n  batch_size: 1\n"
	const route = "    routes:\n      - hosts: [shop.example.com]\n        tls: \"off\"\n"
	for mode, key := range map[string]string{"start_first": "", "stop_first": "    replacement: stop-first\n"} {
		routed := strings.Replace(routedShop, "    port: 8080\n", "    port: 8080\n"+key, 1) + batches
		deployed := func(t *testing.T) *routedWorld {
			t.Helper()
			w := newRoutedWorldOf(t, routed, edgeRepository)
			if first := w.attempt(t.Context(), 1, w.one(), plain(), shared); first.result.Class != exit.Success {
				t.Fatalf("first deployment: got the class %d with %s, want 0", first.result.Class, codes(first.result))
			}
			w.reconfigure(strings.Replace(routed, route, "", 1))
			return w
		}
		full := deployed(t)
		for index, op := range full.attempt(t.Context(), 2, full.two(), plain(), shared).calls[web2] {
			switch op {
			case "state-write", "state-remove", "ContainerCreate", "ContainerStart", "ContainerKill", "ContainerRemove":
			default:
				continue
			}
			t.Run(fmt.Sprintf("%s_%s_%d", mode, op, index+1), func(t *testing.T) {
				t.Parallel()
				w := deployed(t)
				w.attempt(t.Context(), 2, w.two(), at(fault.DeathAfter, web2, index+1), shared)
				// The entry of the ingress decides which container is current,
				// whatever the record names.
				before := w.seen(web2)
				site, _, err := w.edgeOf(web2).Site(t.Context(), before.Live, w.namespace)
				if err != nil && before.State != ingress.Interrupted {
					t.Fatalf("site of web2: got %v, want no error", err)
				}
				entry, held := site.Services[web]
				alias := ""
				if held && entry.Upstream != nil {
					alias = w.pointerOf(web2)
				}
				forwarded := alias != "" && w.caddies[web2].Current("shop-default", web) == alias

				result, _ := w.pruneOnce(3, nil)
				if result.Class != exit.Success {
					t.Fatalf("clean-up: got the exit class %d and %s, want 0", result.Class, codes(result.Result))
				}
				listed, err := w.servers[web2].ContainerList(t.Context(), map[string]string{deploy.LabelService: web})
				if err != nil {
					t.Fatalf("ContainerList: got %v, want no error", err)
				}
				if forwarded && !slices.ContainsFunc(listed, func(c engine.ContainerSummary) bool {
					return strings.HasSuffix(c.Name, alias) && c.State == engine.StateRunning
				}) {
					t.Errorf("containers of web: got %+v, want %q, which the ingress forwards to, running", listed, alias)
				}
				if forwarded && w.caddies[web2].Current("shop-default", web) != alias {
					t.Errorf("switch module: got %q, want it on %q", w.caddies[web2].Current("shop-default", web), alias)
				}
				if after := w.seen(web2); after.State != before.State || after.Live != before.Live || after.Container.ID != before.Container.ID {
					t.Errorf("ingress: got %+v, want it untouched: %+v", after, before)
				}

				if again := w.attempt(t.Context(), 4, w.two(), plain(), shared); again.result.Class != exit.Success {
					t.Fatalf("deployment after the clean-up: got the class %d with %s, want 0", again.result.Class, codes(again.result))
				}
				if got := w.serving(web2); strings.Count(got, web) != 1 {
					t.Errorf("containers of web2 after the deployment: got %q, want one of web", got)
				}
				if site, found, err := w.edgeOf(web2).Site(t.Context(), w.seen(web2).Live, w.namespace); err != nil || found {
					t.Errorf("site of web2: got %+v and %v, want none: the route is withdrawn", site, err)
				}
			})
		}
	}
}
