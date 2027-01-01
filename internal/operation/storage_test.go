package operation

import (
	"context"
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/deploy"
	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/engine/fault"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/output"
)

// The volumes of the service worker in shopVolumes: the managed one by
// its name on a server, and the external one.
const (
	uploadsVolume = "shop-default-uploads"
	reportsVolume = "legacy_reports"
)

// shopVolumes is the configuration shop, whose service worker mounts a
// managed volume, an external one and a path of the server.
const shopVolumes = shop + `    volumes:
      - uploads:/app/uploads
      - {source: legacy_reports, target: /reports, external: true}
      - /srv/data/reports:/data
`

// volumesWorld returns a world with the external volume on the named
// servers.
func volumesWorld(tb testing.TB, external ...string) *world {
	tb.Helper()
	w := newWorld(tb, shopVolumes)
	for _, name := range external {
		w.volume(name, reportsVolume, nil)
	}
	return w
}

// volume creates a volume on a server outside starshift.
func (w *world) volume(server, name string, labels map[string]string) {
	w.tb.Helper()
	if _, err := w.servers[server].VolumeCreate(w.tb.Context(), engine.VolumeSpec{Name: name, Labels: labels}); err != nil {
		w.tb.Fatalf("VolumeCreate: got %v, want no error", err)
	}
}

// labelled returns the labels of a project and environment on a volume.
func labelled(project, environment string) map[string]string {
	return map[string]string{deploy.LabelProject: project, deploy.LabelEnvironment: environment}
}

// neighbour starts a container of no project on web2 that mounts storage
// of the server.
func (w *world) neighbour(mount engine.Mount) {
	w.tb.Helper()
	id, err := w.servers[web2].ContainerCreate(w.tb.Context(), engine.ContainerSpec{Name: "neighbour", Image: imageOne, Mounts: []engine.Mount{mount}})
	if err == nil {
		err = w.servers[web2].ContainerStart(w.tb.Context(), id)
	}
	if err != nil {
		w.tb.Fatalf("the container neighbour: got %v, want it running", err)
	}
}

// volumes returns the names of the volumes of a server.
func (w *world) volumes(server string) string {
	w.tb.Helper()
	listed, err := w.servers[server].VolumeList(w.tb.Context(), nil)
	if err != nil {
		w.tb.Fatalf("VolumeList: got %v, want no error", err)
	}
	var names []string
	for _, volume := range listed {
		names = append(names, volume.Name)
	}
	return strings.Join(names, ",")
}

// A deployment creates the managed volume of an application service on
// every server, with the labels of the project and environment, and mounts
// an external volume as it is. The next release uses the same volumes.
//
// Cases DAT-022-1 and DAT-023-1.
//
// Spec: DAT-022, DAT-023
func TestDeploy_VolumesOfAnApplicationService(t *testing.T) {
	t.Parallel()
	w := volumesWorld(t, web1, web2, web3)
	first, _ := w.deployOnce(1, w.one())
	if first.Class != exit.Success {
		t.Fatalf("first deployment: got the class %d with %s, want 0", first.Class, codes(first))
	}
	for _, name := range w.names {
		managed, err := w.servers[name].VolumeInspect(t.Context(), uploadsVolume)
		if err != nil {
			t.Fatalf("the managed volume on %s: got %v, want it", name, err)
		}
		if managed.Labels[deploy.LabelProject] != "shop" || managed.Labels[deploy.LabelEnvironment] != "default" {
			t.Errorf("labels of the managed volume on %s: got %v, want the project shop and the environment default", name, managed.Labels)
		}
		external, err := w.servers[name].VolumeInspect(t.Context(), reportsVolume)
		if err != nil || len(external.Labels) != 0 {
			t.Errorf("the external volume on %s: got %v and %v, want it without labels", name, external.Labels, err)
		}
	}
	before := w.volumes(web1)
	second, _ := w.deployOnce(2, w.two())
	if second.Class != exit.Success {
		t.Fatalf("second deployment: got the class %d with %s, want 0", second.Class, codes(second))
	}
	if after := w.volumes(web1); after != before {
		t.Errorf("volumes after the second deployment: got %s, want %s", after, before)
	}
}

// A check of the storage that fails on one server ends the deployment in
// the preflight phase, and no server is changed.
//
// Cases DAT-027-1, DAT-027-2, DAT-027-4, DAT-028-1 and DAT-028-3.
//
// Spec: DAT-022, DAT-027, DAT-028
func TestDeploy_StorageRefused(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		external []string
		given    func(w *world)
		code     exit.Code
		want     []string
	}{
		{
			name: "external_volume_missing_on_one_server", external: []string{web1, web3},
			code: exit.VolumeMissing, want: []string{web2, reportsVolume},
		},
		{
			name: "volume_of_another_environment", external: []string{web1, web2, web3},
			given: func(w *world) { w.volume(web2, uploadsVolume, labelled("shop", "staging")) },
			code:  exit.NameCollision, want: []string{uploadsVolume, `"staging"`, `"default"`},
		},
		{
			name: "volume_without_labels", external: []string{web1, web2, web3},
			given: func(w *world) { w.volume(web2, uploadsVolume, nil) },
			code:  exit.NameCollision, want: []string{uploadsVolume, "external: true"},
		},
		{
			name: "external_volume_written_by_another_container", external: []string{web1, web2, web3},
			given: func(w *world) {
				w.neighbour(engine.Mount{Type: engine.MountVolume, Source: reportsVolume, Target: "/reports"})
			},
			code: exit.MountInUse, want: []string{reportsVolume, "neighbour"},
		},
		{
			name: "path_written_by_another_container", external: []string{web1, web2, web3},
			given: func(w *world) {
				w.neighbour(engine.Mount{Type: engine.MountBind, Source: "/srv/data", Target: "/data"})
			},
			code: exit.MountInUse, want: []string{`"/srv/data"`, `"/srv/data/reports"`, "neighbour"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			w := volumesWorld(t, tt.external...)
			if tt.given != nil {
				tt.given(w)
			}
			before := map[string]string{}
			for _, name := range w.names {
				before[name] = w.volumes(name)
			}
			result, events := w.deployOnce(1, w.one())
			errs := events.errorsOf()
			if result.Class != exit.Refused || len(errs) != 1 {
				t.Fatalf("result: got the class %d with %s, want 4 with one error", result.Class, codes(result))
			}
			failure := errs[0]
			if failure.Code != tt.code || failure.Scope.Server != web2 || failure.Scope.Service != worker || failure.Scope.Phase != "preflight" {
				t.Errorf("error: got %s of %+v, want %s of worker on web2 in the preflight phase", failure.Code, failure.Scope, tt.code)
			}
			text := failure.Message + "; " + failure.Cause
			for _, want := range tt.want {
				if !strings.Contains(text, want) {
					t.Errorf("error: got %q, want it to name %s", text, want)
				}
			}
			for _, name := range w.names {
				if after := w.volumes(name); after != before[name] {
					t.Errorf("volumes of %s: got %q, want %q", name, after, before[name])
				}
				listed, err := w.servers[name].ContainerList(t.Context(), map[string]string{deploy.LabelProject: "shop"})
				if err != nil || len(listed) != 0 {
					t.Errorf("containers of the project on %s: got %d and %v, want none", name, len(listed), err)
				}
			}
		})
	}
}

// Another container that mounts the storage read-only does not refuse the
// deployment, and neither does the container that the deployment replaces.
//
// Spec: DAT-028
func TestDeploy_StorageReadByAnotherContainer(t *testing.T) {
	t.Parallel()
	w := volumesWorld(t, web1, web2, web3)
	w.neighbour(engine.Mount{Type: engine.MountVolume, Source: reportsVolume, Target: "/reports", ReadOnly: true})
	if result, _ := w.deployOnce(1, w.one()); result.Class != exit.Success {
		t.Fatalf("first deployment: got the class %d with %s, want 0", result.Class, codes(result))
	}
	if result, _ := w.deployOnce(2, w.two()); result.Class != exit.Success {
		t.Errorf("replacement: got the class %d with %s, want 0", result.Class, codes(result))
	}
}

// The creation of a managed volume is interrupted at every place, and the
// next run reaches the wanted state.
//
// Spec: DAT-022, REL-016
func TestScenario_ManagedVolume(t *testing.T) {
	t.Parallel()
	s := scenarioIn(func(tb testing.TB) *world {
		tb.Helper()
		return volumesWorld(tb, web1, web2, web3)
	}, func(ctx context.Context, w *world, attempt int, reach fleet, events *recorder, held *locks) Result {
		request := w.request(attempt, w.one(), reach, events)
		request.take = held.take
		return Deploy(ctx, request)
	})
	run(t, s, part{kinds: fault.Kinds(), only: firstOf(web1, "VolumeCreate")})
}

// The engine of one server refuses the creation of a managed volume: no
// service on any server is touched, and the next run creates what is
// missing and uses the volumes that exist.
//
// Spec: DAT-022, REL-029, REL-024
func TestDeploy_VolumeThatCannotBeCreated(t *testing.T) {
	t.Parallel()
	w := volumesWorld(t, web1, web2, web3)
	run := w.attempt(t.Context(), 1, w.one(), plain(), func(_ *Request, reach fleet) {
		link := reach.links[web2]
		link.Engine = noVolume{Engine: link.Engine}
		reach.links[web2] = link
	})
	w.check(t, run, expectation{
		outcomes: "web1:not_started web2:not_started web3:not_started", class: exit.Failed, outcome: output.OutcomeFailed, state: output.AfterUnchanged,
		errors: "volume.create_failed/1@web2",
		records: map[string]string{
			web1: "1:one:failed/not_started", web2: "1:one:failed/not_started", web3: "1:one:failed/not_started",
		},
	})
	for _, name := range w.names {
		if got := w.serving(name); got != "" {
			t.Errorf("containers of %s: got %q, want none", name, got)
		}
	}
	again := w.attempt(t.Context(), 2, w.one(), plain(), nil)
	if again.result.Class != exit.Success {
		t.Errorf("second run: got the class %d with %s, want 0", again.result.Class, codes(again.result))
	}
	if got := again.boundaries(web1); strings.Contains(got, "VolumeCreate") {
		t.Errorf("boundaries of %s in the second run: got %q, want the volume of the first run used again", web1, got)
	}
}

// noVolume is an engine that refuses the creation of every volume.
type noVolume struct {
	engine.Engine
}

func (noVolume) VolumeCreate(context.Context, engine.VolumeSpec) (engine.Volume, error) {
	return engine.Volume{}, &engine.ResponseError{Status: 500, Message: "no space left on device"}
}

// A rollback makes the same checks before it changes anything.
//
// Spec: DAT-028, REL-039
func TestRollback_StorageRefused(t *testing.T) {
	t.Parallel()
	w := volumesWorld(t, web1, web2, web3)
	w.deployed()
	if result, _ := w.deployOnce(2, w.two()); result.Class != exit.Success {
		t.Fatalf("second deployment: got the class %d with %s, want 0", result.Class, codes(result))
	}
	w.neighbour(engine.Mount{Type: engine.MountVolume, Source: reportsVolume, Target: "/reports"})
	before := map[string]string{}
	for _, name := range w.names {
		before[name] = w.serving(name)
	}
	result, _ := w.rollbackOnce(3, "", nil)
	if got := codes(result); result.Class != exit.Refused || got != "mount.in_use/4@web2" {
		t.Errorf("rollback: got the class %d with %s, want 4 with mount.in_use/4@web2", result.Class, got)
	}
	for _, name := range w.names {
		if after := w.serving(name); after != before[name] {
			t.Errorf("containers of %s: got %q, want %q", name, after, before[name])
		}
	}
}
