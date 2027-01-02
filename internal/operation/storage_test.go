package operation

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/deploy"
	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/engine/fault"
	"github.com/brmnl/starshift/internal/engine/model"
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
func shopVolumes(source string) string {
	return shop + `    volumes:
      - uploads:/app/uploads
      - {source: legacy_reports, target: /reports, external: true}
      - ` + source + `:/data
`
}

// directory creates a directory below a new temporary one and returns its
// path without symbolic links. Every model server shows the file system
// of the machine of the test.
func directory(tb testing.TB, name string) string {
	tb.Helper()
	root, err := filepath.EvalSymlinks(tb.TempDir())
	if err != nil {
		tb.Fatalf("EvalSymlinks: got %v, want no error", err)
	}
	dir := filepath.Join(root, name)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		tb.Fatalf("MkdirAll: got %v, want no error", err)
	}
	return dir
}

// volumesWorld returns a world with the external volume on the named
// servers.
func volumesWorld(tb testing.TB, external ...string) *world {
	tb.Helper()
	return volumesWorldOn(tb, directory(tb, "data/reports"), external...)
}

// volumesWorldOn returns a world as volumesWorld does, whose service
// worker mounts the given path of the server.
func volumesWorldOn(tb testing.TB, source string, external ...string) *world {
	tb.Helper()
	w := newWorld(tb, shopVolumes(source))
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
	w.neighbourOn(web2, mount)
}

// neighbourOn starts a container as neighbour does, on a server.
func (w *world) neighbourOn(server string, mount engine.Mount) {
	w.tb.Helper()
	id, err := w.servers[server].ContainerCreate(w.tb.Context(), engine.ContainerSpec{Name: "neighbour", Image: imageOne, Mounts: []engine.Mount{mount}})
	if err == nil {
		err = w.servers[server].ContainerStart(w.tb.Context(), id)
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

// A created volume carries the hash of its definition. A volume without
// that label, and one with another hash, is the same volume for every
// command: a deployment uses it as it is and reports nothing, a removal
// keeps it as a managed volume, and volume remove deletes it.
//
// Case DAT-022-4.
//
// Spec: DAT-022, DAT-040, OPR-034
func TestVolumes_DefinitionHash(t *testing.T) {
	t.Parallel()
	w := volumesWorld(t, web1, web2, web3)
	given := map[string]string{web1: "", web2: "1:" + strings.Repeat("0", 64)}
	for name, hash := range given {
		labels := shopLabels()
		if hash != "" {
			labels[deploy.LabelHash] = hash
		}
		w.volume(name, uploadsVolume, labels)
	}
	result, events := w.deployOnce(1, w.one())
	if result.Class != exit.Success {
		t.Fatalf("deployment: got the class %d with %s, want 0", result.Class, codes(result))
	}
	for _, event := range events.events {
		if warned, is := event.(output.Warned); is {
			t.Errorf("deployment: got the warning %s: %s, want none", warned.Code, warned.Message)
		}
	}
	hashes := map[string]string{}
	for _, name := range w.names {
		held, err := w.servers[name].VolumeInspect(t.Context(), uploadsVolume)
		if err != nil {
			t.Fatalf("the volume on %s: got %v, want it", name, err)
		}
		hashes[name] = held.Labels[deploy.LabelHash]
	}
	if hashes[web1] != given[web1] || hashes[web2] != given[web2] {
		t.Errorf("hashes of the volumes that existed: got %q, want them as they were", hashes)
	}
	if hash := hashes[web3]; len(hash) != 66 || !strings.HasPrefix(hash, "1:") || hash == given[web2] {
		t.Errorf("hash of the created volume: got %q, want the version 1 and a SHA-256 hash", hash)
	}
	removed, _ := w.removeOnce(2, nil)
	if removed.Class != exit.Success {
		t.Fatalf("removal: got the class %d with %s, want 0", removed.Class, codes(removed.Result))
	}
	for _, name := range w.names {
		planned, _ := removed.Removal.Server(name)
		if kept := strings.Join(planned.Lines(), "\n"); !strings.Contains(kept, "volume "+uploadsVolume+": volume; removed by starshift volume remove") {
			t.Errorf("plan of the removal on %s: got\n%s\nwant the volume as a managed one", name, kept)
		}
	}
	deleted, _ := w.volumeRemove(3, plain(), []string{uploadsVolume}, []string{"uploads"}, nil)
	if deleted.Class != exit.Success {
		t.Fatalf("deletion: got the class %d with %s, want 0", deleted.Class, codes(deleted.Result))
	}
	for _, name := range w.names {
		if left := w.volumes(name); strings.Contains(left, uploadsVolume) {
			t.Errorf("volumes of %s: got %q, want %s deleted", name, left, uploadsVolume)
		}
	}
}

// A check of the storage that fails on one server ends the deployment in
// the preflight phase, and no server is changed.
//
// Cases DAT-027-1, DAT-027-2, DAT-027-4 and DAT-028-1.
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
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			w := volumesWorld(t, tt.external...)
			if tt.given != nil {
				tt.given(w)
			}
			w.refusedStorage(worker, tt.code, []string{web2}, tt.want...)
		})
	}
}

// refusedStorage deploys and expects that the check of the storage of a
// service refuses the deployment on the named servers alone, and that no
// server is changed.
func (w *world) refusedStorage(service string, code exit.Code, on []string, wanted ...string) {
	w.tb.Helper()
	before := map[string]string{}
	for _, name := range w.names {
		before[name] = w.volumes(name)
	}
	result, events := w.deployOnce(1, w.one())
	errs := events.errorsOf()
	if result.Class != exit.Refused || len(errs) != len(on) {
		w.tb.Fatalf("result: got the class %d with %s, want 4 with %d errors", result.Class, codes(result), len(on))
	}
	var servers []string
	for _, failure := range errs {
		servers = append(servers, failure.Scope.Server)
		if failure.Code != code || failure.Scope.Service != service || failure.Scope.Phase != "preflight" {
			w.tb.Errorf("error: got %s of %+v, want %s of %s in the preflight phase", failure.Code, failure.Scope, code, service)
		}
		text := failure.Message + "; " + failure.Cause
		for _, want := range wanted {
			if !strings.Contains(text, want) {
				w.tb.Errorf("error: got %q, want it to name %s", text, want)
			}
		}
	}
	slices.Sort(servers)
	if !slices.Equal(servers, on) {
		w.tb.Errorf("servers of the errors: got %q, want %q", servers, on)
	}
	for _, name := range w.names {
		if after := w.volumes(name); after != before[name] {
			w.tb.Errorf("volumes of %s: got %q, want %q", name, after, before[name])
		}
		listed, err := w.servers[name].ContainerList(w.tb.Context(), map[string]string{deploy.LabelProject: "shop"})
		if err != nil || len(listed) != 0 {
			w.tb.Errorf("containers of the project on %s: got %d and %v, want none", name, len(listed), err)
		}
	}
}

// link creates a symbolic link beside a directory and returns its path.
func link(tb testing.TB, target, name string) string {
	tb.Helper()
	path := filepath.Join(filepath.Dir(target), name)
	if err := os.Symlink(target, path); err != nil {
		tb.Fatalf("Symlink: got %v, want no error", err)
	}
	return path
}

// Two sources of bind mounts are the same storage when one contains the
// other, also where one of them is named by a symbolic link, on either
// side. Nothing is changed, and the message names the other container.
//
// Cases DAT-028-3 and DAT-028-4.
//
// Spec: DAT-028
func TestDeploy_PathWrittenByAnotherContainer(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		// paths returns the source of the service and that of the other
		// container.
		paths func(tb testing.TB, reports string) (source, other string)
	}{
		{name: "parent_directory", paths: func(_ testing.TB, reports string) (string, string) { return reports, filepath.Dir(reports) }},
		{name: "link_in_the_service", paths: func(tb testing.TB, reports string) (string, string) {
			tb.Helper()
			return link(tb, reports, "current"), reports
		}},
		{name: "link_in_the_other_container", paths: func(tb testing.TB, reports string) (string, string) {
			tb.Helper()
			return reports, link(tb, reports, "current")
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			source, other := tt.paths(t, directory(t, "data/reports"))
			w := volumesWorldOn(t, source, web1, web2, web3)
			w.neighbour(engine.Mount{Type: engine.MountBind, Source: other, Target: "/data"})
			w.refusedStorage(worker, exit.MountInUse, []string{web2}, strconv.Quote(source), strconv.Quote(other), "neighbour")
		})
	}
}

// A source of a bind mount that does not exist refuses the deployment
// before anything is changed, and nothing creates it. The model servers
// share the file system of the test, so the path is missing on each.
//
// Case DAT-024-1.
//
// Spec: DAT-024, DAT-027
func TestDeploy_PathMissing(t *testing.T) {
	t.Parallel()
	source := filepath.Join(directory(t, "data"), "reports")
	w := volumesWorldOn(t, source, web1, web2, web3)
	w.refusedStorage(worker, exit.MountSourceMissing, []string{web1, web2, web3}, strconv.Quote(source), `"/data"`)
	if _, err := os.Lstat(source); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the path after the refusal: got %v, want it missing", err)
	}
}

// A path that the account on the server cannot see is no refusal: the
// deployment warns and leaves the decision to the engine.
//
// Spec: DAT-024, DAT-027, DAT-028
func TestDeploy_PathNotVisible(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("root sees every path")
	}
	source := directory(t, "closed/reports")
	closed := filepath.Dir(source)
	if err := os.Chmod(closed, 0); err != nil {
		t.Fatalf("Chmod: got %v, want no error", err)
	}
	t.Cleanup(func() { _ = os.Chmod(closed, 0o700) }) //nolint:gosec // The test removes its own directory afterwards.
	w := volumesWorldOn(t, source, web1, web2, web3)
	result, events := w.deployOnce(1, w.one())
	if result.Class != exit.Success {
		t.Fatalf("deployment: got the class %d with %s, want 0", result.Class, codes(result))
	}
	for _, name := range w.names {
		if !events.warned(warningSourceNotChecked, name) {
			t.Errorf("warnings of %s: got none with the code %s, want one", name, warningSourceNotChecked)
		}
	}
}

// The shell of the server does not resolve a symbolic link to a single
// file: the source is compared as it is written, and a warning names it.
//
// Case DAT-028-7.
//
// Spec: DAT-028
func TestDeploy_PathIsALinkToAFile(t *testing.T) {
	t.Parallel()
	reports := directory(t, "data/reports")
	file := filepath.Join(reports, "app.db")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatalf("WriteFile: got %v, want no error", err)
	}
	source := link(t, file, "current.db")
	w := volumesWorldOn(t, source, web1, web2, web3)
	result, events := w.deployOnce(1, w.one())
	if result.Class != exit.Success {
		t.Fatalf("deployment: got the class %d with %s, want 0", result.Class, codes(result))
	}
	for _, name := range w.names {
		if !events.warned(warningSourceNotChecked, name) {
			t.Errorf("warnings of %s: got none with the code %s, want one", name, warningSourceNotChecked)
		}
	}
	// A task that mounts the same source warns of it as well. The service
	// does not run then, because it writes to the source.
	listed, err := w.servers[web1].ContainerList(t.Context(), map[string]string{deploy.LabelService: worker})
	if err != nil || len(listed) != 1 {
		t.Fatalf("containers of %s on %s: got %d with the error %v, want one", worker, web1, len(listed), err)
	}
	if err := w.servers[web1].ContainerKill(t.Context(), listed[0].ID, "SIGKILL"); err != nil {
		t.Fatalf("ContainerKill: got %v, want no error", err)
	}
	limit := time.Minute
	got := w.task(t.Context(), 2, []string{web1}, "bin/count", plain(), func(r *TaskRequest) { r.Service, r.Limit = worker, &limit })
	if len(got.result.Runs) != 1 || got.result.Runs[0].Container == "" || !got.events.warned(warningSourceNotChecked, web1) {
		t.Errorf("task: got the errors %q, want its container created and the warning %s", taskCodes(got.result), warningSourceNotChecked)
	}
}

// notChecked returns the warnings of a server about sources of bind mounts
// that were not checked completely.
func (r *recorder) notChecked(server string) []output.Warned {
	r.mu.Lock()
	defer r.mu.Unlock()
	var warnings []output.Warned
	for _, e := range r.events {
		if warning, is := e.(output.Warned); is && warning.Code == warningSourceNotChecked && warning.Server == server {
			warnings = append(warnings, warning)
		}
	}
	return warnings
}

// The source of another container that is a symbolic link to a single file
// is compared as it is written, so a use of the same storage may be missed.
// One warning names the container and the path, for an application service,
// for a stateful service and for a task, and the check before the creation
// of a container does not repeat it.
//
// Cases DAT-028-8 to DAT-028-10.
//
// Spec: DAT-028
func TestDeploy_PathOfAnotherContainerNotResolved(t *testing.T) {
	t.Parallel()
	reports := directory(t, "data/reports")
	file := filepath.Join(reports, "app.db")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatalf("WriteFile: got %v, want no error", err)
	}
	other := filepath.Join(directory(t, "elsewhere"), "current.db")
	if err := os.Symlink(file, other); err != nil {
		t.Fatalf("Symlink: got %v, want no error", err)
	}
	warnedOnce := func(t *testing.T, events *recorder, server, service string, phase output.Phase) {
		t.Helper()
		got := events.notChecked(server)
		if len(got) != 1 || got[0].Service != service || got[0].Phase != phase || !strings.Contains(got[0].Message, strconv.Quote(other)+` of the container "neighbour"`) {
			t.Errorf("warnings of %s: got %+v, want one of %s in the phase %s that names the path and the container", server, got, service, phase)
		}
	}
	t.Run("application_service_and_task", func(t *testing.T) {
		t.Parallel()
		w := volumesWorldOn(t, reports, web1, web2, web3)
		w.neighbour(engine.Mount{Type: engine.MountBind, Source: other, Target: "/data/current.db"})
		result, events := w.deployOnce(1, w.one())
		if result.Class != exit.Success {
			t.Fatalf("deployment: got the class %d with %s, want 0", result.Class, codes(result))
		}
		warnedOnce(t, events, web2, worker, output.PhasePreflight)
		if got := events.notChecked(web1); len(got) != 0 {
			t.Errorf("warnings of %s: got %+v, want none", web1, got)
		}
		// The service does not run during the task, because it writes to the
		// same path.
		listed, err := w.servers[web2].ContainerList(t.Context(), map[string]string{deploy.LabelService: worker})
		if err != nil || len(listed) != 1 {
			t.Fatalf("containers of %s on %s: got %d with the error %v, want one", worker, web2, len(listed), err)
		}
		if err := w.servers[web2].ContainerKill(t.Context(), listed[0].ID, "SIGKILL"); err != nil {
			t.Fatalf("ContainerKill: got %v, want no error", err)
		}
		limit := time.Minute
		got := w.task(t.Context(), 2, []string{web2}, "bin/count", plain(), func(r *TaskRequest) { r.Service, r.Limit = worker, &limit })
		if len(got.result.Runs) != 1 || got.result.Runs[0].Container == "" {
			t.Fatalf("task: got the errors %q, want its container created", taskCodes(got.result))
		}
		warnedOnce(t, got.events, web2, worker, output.PhaseRollout)
	})
	t.Run("stateful_service", func(t *testing.T) {
		t.Parallel()
		w := statefulWorld(t, shopStateful+"      - "+reports+":/archive\n")
		w.servers[web1].AddImage(model.Image{Process: healthy()}, imageOne)
		w.neighbourOn(web1, engine.Mount{Type: engine.MountBind, Source: other, Target: "/data/current.db"})
		run := w.attempt(t.Context(), 1, versioned(versionOne), plain(), withDatabase(taggedOne))
		if run.result.Class != exit.Success {
			t.Fatalf("deployment: got the class %d with %s, want 0", run.result.Class, codes(run.result))
		}
		warnedOnce(t, run.events, web1, database, output.PhasePreflight)
	})
}

// A path that is mounted read-only or shared takes no part in the check of
// exclusive use, so the warning of one that the account cannot see speaks
// of its existence only.
//
// Spec: DAT-024, DAT-028
func TestDeploy_ReadOnlyPathNotVisible(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("root sees every path")
	}
	for _, option := range []string{"read_only: true", "shared: true"} {
		source := directory(t, "closed/reports")
		closed := filepath.Dir(source)
		if err := os.Chmod(closed, 0); err != nil {
			t.Fatalf("Chmod: got %v, want no error", err)
		}
		t.Cleanup(func() { _ = os.Chmod(closed, 0o700) }) //nolint:gosec // The test removes its own directory afterwards.
		w := newWorld(t, shop+"    volumes:\n      - {source: "+source+", target: /data, "+option+"}\n")
		result, events := w.deployOnce(1, w.one())
		if result.Class != exit.Success {
			t.Fatalf("deployment with %s: got the class %d with %s, want 0", option, result.Class, codes(result))
		}
		got := events.notChecked(web1)
		if len(got) != 1 || !strings.Contains(got[0].Message, "it was not checked whether the path "+strconv.Quote(source)+" exists") || strings.Contains(got[0].Message, "other container") {
			t.Errorf("warnings with %s: got %+v, want one that speaks of the existence of the path only", option, got)
		}
	}
}

// A path that a deployment mounts keeps its content, its mode and its
// owner, and no warning is given for it.
//
// Spec: DAT-024
func TestDeploy_PathLeftAsItIs(t *testing.T) {
	t.Parallel()
	source := directory(t, "data/reports")
	if err := os.WriteFile(filepath.Join(source, "kept"), []byte("kept"), 0o600); err != nil {
		t.Fatalf("WriteFile: got %v, want no error", err)
	}
	before, err := os.Stat(source)
	if err != nil {
		t.Fatalf("Stat: got %v, want no error", err)
	}
	w := volumesWorldOn(t, source, web1, web2, web3)
	result, events := w.deployOnce(1, w.one())
	if result.Class != exit.Success || events.warned(warningSourceNotChecked, web1) {
		t.Fatalf("deployment: got the class %d with %s, want 0 without a warning of the path", result.Class, codes(result))
	}
	after, err := os.Stat(source)
	if err != nil || after.Mode() != before.Mode() || !after.ModTime().Equal(before.ModTime()) {
		t.Errorf("the path after the deployment: got %v and %v, want it as before", after, err)
	}
}

// The path that a stateful service mounts is checked before its creation.
//
// Spec: DAT-024, DAT-027
func TestDeploy_PathOfAStatefulServiceMissing(t *testing.T) {
	t.Parallel()
	source := filepath.Join(directory(t, "data"), "archive")
	w := statefulWorld(t, shopStateful+"      - "+source+":/archive\n")
	run := w.attempt(t.Context(), 1, versioned(versionOne), plain(), withDatabase(taggedOne))
	errs := run.events.errorsOf()
	if run.result.Class != exit.Refused || len(errs) != 1 || errs[0].Code != exit.MountSourceMissing || errs[0].Scope.Service != database || errs[0].Scope.Server != web1 {
		t.Fatalf("deployment: got the class %d with %s, want 4 with %s of %s on %s", run.result.Class, codes(run.result), exit.MountSourceMissing, database, web1)
	}
	if !strings.Contains(errs[0].Cause, strconv.Quote(source)) || w.volumes(web1) != "" {
		t.Errorf("refusal: got the cause %q and the volumes %q, want the path named and no volume created", errs[0].Cause, w.volumes(web1))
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
	// Every world mounts the same path, so that the definitions are equal.
	source := directory(t, "data/reports")
	s := scenarioIn(func(tb testing.TB) *world {
		tb.Helper()
		return volumesWorldOn(tb, source, web1, web2, web3)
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

// A deployment warns, for each volume path that the image of an
// application service declares and that no volume covers, on every server,
// also where the server holds the image only after the pull. The warnings
// are part of the plan of the result. An anonymous volume goes with its
// container: after ten deployments each server holds those of its
// containers and no other.
//
// Cases DAT-029-1 and DAT-029-2.
//
// Spec: DAT-029, REL-013
func TestDeploy_VolumePathNotCovered(t *testing.T) {
	t.Parallel()
	w := newWorldOf(t, shop+"    volumes: [\"uploads:/app/uploads\"]\n", shape{registry: true})
	for _, name := range w.names {
		for image, tag := range map[string]string{imageOne: taggedOne, imageTwo: taggedTwo} {
			w.servers[name].Publish(model.Image{Process: healthy(), StartPeriod: true, Volumes: []string{"/app/tmp", "/app/uploads"}}, image, tag)
		}
	}
	const code = "plan.volume_path_not_covered"
	var want []string
	for _, name := range w.names {
		want = append(want, name+"/web: /app/tmp", name+"/web: /app/uploads", name+"/worker: /app/tmp")
	}
	line := func(server, service, message string) string {
		_, quoted, _ := strings.Cut(message, `"`)
		path, _, _ := strings.Cut(quoted, `"`)
		return server + "/" + service + ": " + path
	}
	for number := 1; number <= 10; number++ {
		version, tagged := versionOne, taggedOne
		if number%2 == 0 {
			version, tagged = versionTwo, taggedTwo
		}
		run := w.attempt(t.Context(), number, versioned(version), plain(), named(tagged))
		if run.result.Class != exit.Success {
			t.Fatalf("deployment %d: got the class %d with %s, want 0", number, run.result.Class, codes(run.result))
		}
		var planned, reported []string
		for _, warning := range run.result.Plan.Warnings {
			if warning.Condition == code {
				planned = append(planned, line(warning.Server, warning.Service, warning.Message))
			}
		}
		for _, e := range run.events.events {
			if warning, is := e.(output.Warned); is && warning.Code == code {
				reported = append(reported, line(warning.Server, warning.Service, warning.Message))
			}
		}
		slices.Sort(planned)
		slices.Sort(reported)
		if !slices.Equal(planned, want) || !slices.Equal(reported, want) {
			t.Errorf("warnings of deployment %d: got %q in the plan and %q reported, want %q", number, planned, reported, want)
		}
	}
	for _, name := range w.names {
		listed, err := w.servers[name].ContainerList(t.Context(), nil)
		if err != nil || len(listed) != 2 {
			t.Fatalf("containers of %s: got %d and %v, want web and worker", name, len(listed), err)
		}
		mounted := map[string]bool{}
		for _, c := range listed {
			for _, mount := range c.Mounts {
				mounted[mount.Source] = true
			}
		}
		held := strings.Split(w.volumes(name), ",")
		// Two anonymous volumes of web, one of worker, and its managed one.
		if len(held) != 4 || slices.ContainsFunc(held, func(volume string) bool { return !mounted[volume] }) {
			t.Errorf("volumes of %s: got %q, want the four that the containers mount", name, held)
		}
	}
}
